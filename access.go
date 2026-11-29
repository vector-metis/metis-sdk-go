package metis

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 应用权限与组织目录（平台 ADR-0094）。
//
// 平台保存功能权限的授予并计算数据范围；应用保存自己的数据授权，用 GrantMatches、
// HighestLevel 在本地判断。Can、Scope、ScopeAllows、GrantMatches、HighestLevel 与其它语言
// SDK 的行为由公开契约 fixtures/access.json 固定。所有 64 位 ID 都是十进制字符串。

// AccessCacheTTL 是 Access 结果的缓存时间：撤销授予后最长 30 秒在应用侧生效。
// 敏感操作前用 refresh=true 强制读取最新结果。
const AccessCacheTTL = 30 * time.Second

// DataScope 是一个数据范围权限点的范围。
//   - All 且 AllExceptOrgIDs 为空：全部数据；
//   - All 且 AllExceptOrgIDs 非空：除这些组织外的全部数据（含没有归属组织的数据）；
//   - 其余：Self（归属用户是本人）与 OrgIDs 的并集。
type DataScope struct {
	All             bool     `json:"all"`
	Self            bool     `json:"self"`
	OrgIDs          []string `json:"orgIds"`
	AllExceptOrgIDs []string `json:"allExceptOrgIds"`
}

// AppAccess 是用户在某租户、本应用内的权限。
type AppAccess struct {
	UserID   string `json:"userId"`
	TenantID string `json:"tenantId"`
	// Permissions 是用户拥有的权限点短键。
	Permissions []string `json:"permissions"`
	// Scopes 只包含用户拥有的数据范围权限点。
	Scopes map[string]DataScope `json:"scopes"`
	// Principals 是主体展开：user:N、org:N、org:N/*、group:N、tenant、role:N。
	Principals []string `json:"principals"`
	Revision   string   `json:"revision"`
}

// DataGrant 是应用数据库中的一条数据授权，判断只需要这些字段。
type DataGrant struct {
	Principal string     `json:"principal"`
	Level     string     `json:"level"`
	Except    []string   `json:"except,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// Can 判断用户是否拥有功能权限点。
func Can(access AppAccess, key string) bool { return slices.Contains(access.Permissions, key) }

// Scope 返回数据范围；用户没有该权限点时返回空范围（不允许任何数据）。
func Scope(access AppAccess, key string) DataScope {
	if !Can(access, key) {
		return DataScope{OrgIDs: []string{}, AllExceptOrgIDs: []string{}}
	}
	scope := access.Scopes[key]
	if scope.OrgIDs == nil {
		scope.OrgIDs = []string{}
	}
	if scope.AllExceptOrgIDs == nil {
		scope.AllExceptOrgIDs = []string{}
	}
	return scope
}

// ScopeAllows 判断单条数据是否在范围内，与推荐 SQL 条件等价：
//
//	(all AND (owner_org_id IS NULL OR NOT owner_org_id = ANY(allExceptOrgIds)))
//	OR (self AND owner_user_id = userID) OR owner_org_id = ANY(orgIds)
//
// ownerUserID、ownerOrgID 为空或 "0" 表示没有归属。
func ScopeAllows(scope DataScope, ownerUserID, ownerOrgID, userID string) bool {
	org := normalizeOwner(ownerOrgID)
	if scope.All && (org == "" || !slices.Contains(scope.AllExceptOrgIDs, org)) {
		return true
	}
	if owner := normalizeOwner(ownerUserID); scope.Self && owner != "" && owner == normalizeOwner(userID) {
		return true
	}
	return org != "" && slices.Contains(scope.OrgIDs, org)
}

func normalizeOwner(value string) string {
	value = strings.TrimSpace(value)
	if value == "0" {
		return ""
	}
	return value
}

// GrantMatches 判断一条数据授权是否命中：principal 在主体展开中，except 中没有任何一项在主体展开中，
// 且未过期（ExpiresAt 严格晚于 now）。
func GrantMatches(grant DataGrant, principals []string, now time.Time) bool {
	if grant.ExpiresAt != nil && !grant.ExpiresAt.After(now) {
		return false
	}
	if !slices.Contains(principals, grant.Principal) {
		return false
	}
	for _, except := range grant.Except {
		if slices.Contains(principals, except) {
			return false
		}
	}
	return true
}

// HighestLevel 返回命中授权中的最高级别；levels 按从低到高给出，不在 levels 中的级别忽略；没有命中返回空字符串。
func HighestLevel(grants []DataGrant, principals []string, levels []string, now time.Time) string {
	best := -1
	for _, grant := range grants {
		if position := slices.Index(levels, grant.Level); position > best && GrantMatches(grant, principals, now) {
			best = position
		}
	}
	if best < 0 {
		return ""
	}
	return levels[best]
}

// accessCache 按（租户、用户）缓存 Access 结果。
type accessCache struct {
	mu      sync.Mutex
	entries map[string]accessCacheEntry
}

type accessCacheEntry struct {
	expires time.Time
	value   AppAccess
}

func (cache *accessCache) get(key string, now time.Time) (AppAccess, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry, found := cache.entries[key]
	if !found || !now.Before(entry.expires) {
		return AppAccess{}, false
	}
	return entry.value, true
}

func (cache *accessCache) put(key string, value AppAccess, now time.Time) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	// 用户数很少，超过上限时整体清空即可，不做 LRU。
	if cache.entries == nil || len(cache.entries) > 10000 {
		cache.entries = make(map[string]accessCacheEntry)
	}
	cache.entries[key] = accessCacheEntry{expires: now.Add(AccessCacheTTL), value: value}
}

func requireIDs(values ...string) error {
	for _, value := range values {
		if !asciiDigits(strings.TrimSpace(value)) {
			return fmt.Errorf("%w: IDs must be decimal strings", ErrInvalidConfig)
		}
	}
	return nil
}

// Access 返回用户在 tenantID 中本应用的权限，缓存 30 秒；refresh=true 强制读取。
// 用户不是该租户有效成员时返回 Status 404 的 APIError；应用未向租户开通时返回 403。
func (client *Client) Access(ctx context.Context, userID, tenantID string, refresh bool) (AppAccess, error) {
	userID, tenantID = strings.TrimSpace(userID), strings.TrimSpace(tenantID)
	if err := requireIDs(userID, tenantID); err != nil {
		return AppAccess{}, err
	}
	key := tenantID + ":" + userID
	if !refresh {
		if cached, ok := client.access.get(key, time.Now()); ok {
			return cached, nil
		}
	}
	var access AppAccess
	if err := client.get(ctx, client.runtimePath("users", userID, "access")+"?tenant_id="+url.QueryEscape(tenantID), true, &access); err != nil {
		return AppAccess{}, err
	}
	client.access.put(key, access, time.Now())
	return access, nil
}

// AccessMany 一次读取最多 100 位用户的权限，按请求顺序返回；不是有效成员的用户不出现。结果会写入缓存。
func (client *Client) AccessMany(ctx context.Context, userIDs []string, tenantID string) ([]AppAccess, error) {
	if len(userIDs) == 0 || len(userIDs) > 100 {
		return nil, fmt.Errorf("%w: userIDs must contain 1-100 IDs", ErrInvalidConfig)
	}
	if err := requireIDs(append([]string{tenantID}, userIDs...)...); err != nil {
		return nil, err
	}
	var response struct {
		Items []AppAccess `json:"items"`
	}
	if err := client.post(ctx, client.runtimePath()+"/access:batch", map[string]any{"tenantId": strings.TrimSpace(tenantID), "userIds": userIDs}, &response); err != nil {
		return nil, err
	}
	now := time.Now()
	for _, item := range response.Items {
		client.access.put(item.TenantID+":"+item.UserID, item, now)
	}
	return response.Items, nil
}

// OrganizationRef 是用户所属的一个组织。
type OrganizationRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Primary bool   `json:"primary"`
}

// GroupRef 是用户所属的一个用户组。
type GroupRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// DirectoryUser 是目录中的有效成员；CanUseApp 表示其能否使用本应用。
type DirectoryUser struct {
	UserID        string            `json:"userId"`
	Name          string            `json:"name"`
	Email         string            `json:"email"`
	AvatarURL     string            `json:"avatarUrl"`
	Title         string            `json:"title"`
	CanUseApp     bool              `json:"canUseApp"`
	Organizations []OrganizationRef `json:"organizations"`
}

// DirectoryUserPage 是成员分页结果。
type DirectoryUserPage struct {
	Users []DirectoryUser `json:"users"`
	Total string          `json:"total"`
}

// DirectoryLead 是组织的一位负责人。
type DirectoryLead struct {
	UserID string `json:"userId"`
	Name   string `json:"name"`
}

// DirectoryOrganization 是组织；根组织 ParentID 为 "0" 或空。
type DirectoryOrganization struct {
	ID       string          `json:"id"`
	ParentID string          `json:"parentId"`
	Name     string          `json:"name"`
	Leads    []DirectoryLead `json:"leads"`
}

// DirectoryGroup 是用户组；MemberCount 只计有效成员。
type DirectoryGroup struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	MemberCount string `json:"memberCount"`
}

// DirectoryEntry 是搜索结果中的一项。
type DirectoryEntry struct {
	Principal   string `json:"principal"`
	Type        string `json:"type"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// PrincipalDescription 是主体解析结果；Valid 为 false 表示无效、不存在或不属于本租户。
type PrincipalDescription struct {
	Principal       string `json:"principal"`
	Valid           bool   `json:"valid"`
	Type            string `json:"type"`
	ID              string `json:"id"`
	Name            string `json:"name"`
	IncludeChildren bool   `json:"includeChildren"`
}

// LeadLevel 是负责人链的一级。
type LeadLevel struct {
	Level          int             `json:"level"`
	OrganizationID string          `json:"organizationId"`
	Users          []DirectoryUser `json:"users"`
}

// DirectoryEvent 是一条目录变更；Kind 取值见平台文档“权限与组织”。
type DirectoryEvent struct {
	ID              string   `json:"id"`
	Kind            string   `json:"kind"`
	UserID          string   `json:"userId"`
	OrganizationID  string   `json:"organizationId"`
	GroupID         string   `json:"groupId"`
	OrganizationIDs []string `json:"organizationIds"`
	UserIDs         []string `json:"userIds"`
	RemovedUserIDs  []string `json:"removedUserIds"`
	FromParentID    string   `json:"fromParentId"`
	ToParentID      string   `json:"toParentId"`
	CreatedAt       string   `json:"createdAt"`
}

// DirectoryEventPage 是一批事件；没有新事件时 NextCursor 等于请求的游标。
type DirectoryEventPage struct {
	Events     []DirectoryEvent `json:"events"`
	NextCursor string           `json:"nextCursor"`
}

// directory 读取需要目录访问的接口；未声明或已被平台关闭时返回 Reason 为 DIRECTORY_ACCESS_DISABLED 的 APIError。
// 目录结果不缓存。
func (client *Client) directory(ctx context.Context, tenantID, path string, query url.Values, target any) error {
	if err := requireIDs(tenantID); err != nil {
		return err
	}
	if query == nil {
		query = url.Values{}
	}
	query.Set("tenant_id", strings.TrimSpace(tenantID))
	return client.get(ctx, client.runtimePath()+path+"?"+query.Encode(), true, target)
}

func pageQuery(page, pageSize int) url.Values {
	query := url.Values{}
	if page > 0 {
		query.Set("page", strconv.Itoa(page))
	}
	if pageSize > 0 {
		query.Set("page_size", strconv.Itoa(pageSize))
	}
	return query
}

// Organizations 返回租户全部组织（平铺）。
func (client *Client) Organizations(ctx context.Context, tenantID string) ([]DirectoryOrganization, error) {
	var response struct {
		Organizations []DirectoryOrganization `json:"organizations"`
	}
	err := client.directory(ctx, tenantID, "/directory/organizations", nil, &response)
	return response.Organizations, err
}

// OrganizationMembers 分页返回组织成员；recursive 时含全部下级组织成员。pageSize 最大 100。
func (client *Client) OrganizationMembers(ctx context.Context, tenantID, organizationID string, recursive bool, page, pageSize int) (DirectoryUserPage, error) {
	if err := requireIDs(organizationID); err != nil {
		return DirectoryUserPage{}, err
	}
	query := pageQuery(page, pageSize)
	query.Set("recursive", strconv.FormatBool(recursive))
	var response DirectoryUserPage
	err := client.directory(ctx, tenantID, "/directory/organizations/"+url.PathEscape(organizationID)+"/members", query, &response)
	return response, err
}

// Groups 分页返回用户组，可按名称筛选；第二个返回值是总数。
func (client *Client) Groups(ctx context.Context, tenantID, nameQuery string, page, pageSize int) ([]DirectoryGroup, string, error) {
	query := pageQuery(page, pageSize)
	if nameQuery != "" {
		query.Set("query", nameQuery)
	}
	var response struct {
		Groups []DirectoryGroup `json:"groups"`
		Total  string           `json:"total"`
	}
	err := client.directory(ctx, tenantID, "/directory/groups", query, &response)
	return response.Groups, response.Total, err
}

// GroupMembers 分页返回用户组成员。
func (client *Client) GroupMembers(ctx context.Context, tenantID, groupID string, page, pageSize int) (DirectoryUserPage, error) {
	if err := requireIDs(groupID); err != nil {
		return DirectoryUserPage{}, err
	}
	var response DirectoryUserPage
	err := client.directory(ctx, tenantID, "/directory/groups/"+url.PathEscape(groupID)+"/members", pageQuery(page, pageSize), &response)
	return response, err
}

// SearchDirectory 按名称混合搜索；types 为空表示 user、org、group 全部，limit 为每类上限（最大 50）。
func (client *Client) SearchDirectory(ctx context.Context, tenantID, q string, types []string, limit int) ([]DirectoryEntry, error) {
	query := url.Values{"q": {q}}
	for _, item := range types {
		query.Add("types", item)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	var response struct {
		Items []DirectoryEntry `json:"items"`
	}
	err := client.directory(ctx, tenantID, "/directory/search", query, &response)
	return response.Items, err
}

// Leads 返回用户的负责人链，从近到远，最多 levels 级（1–10，0 使用平台默认）。
func (client *Client) Leads(ctx context.Context, tenantID, userID string, levels int) ([]LeadLevel, error) {
	if err := requireIDs(userID); err != nil {
		return nil, err
	}
	query := url.Values{}
	if levels > 0 {
		query.Set("levels", strconv.Itoa(levels))
	}
	var response struct {
		Levels []LeadLevel `json:"levels"`
	}
	err := client.directory(ctx, tenantID, "/users/"+url.PathEscape(userID)+"/leads", query, &response)
	return response.Levels, err
}

// Subordinates 返回用户担任负责人的组织的成员；recursive 时含下级组织成员。
func (client *Client) Subordinates(ctx context.Context, tenantID, userID string, recursive bool) (DirectoryUserPage, error) {
	if err := requireIDs(userID); err != nil {
		return DirectoryUserPage{}, err
	}
	var response DirectoryUserPage
	err := client.directory(ctx, tenantID, "/users/"+url.PathEscape(userID)+"/subordinates", url.Values{"recursive": {strconv.FormatBool(recursive)}}, &response)
	return response, err
}

// Describe 把主体解析为显示名，一次最多 200 个，按请求顺序返回。
// 保存托管弹窗返回的授权前，后端必须用它确认所有主体属于本租户。
func (client *Client) Describe(ctx context.Context, tenantID string, principals []string) ([]PrincipalDescription, error) {
	if err := requireIDs(tenantID); err != nil {
		return nil, err
	}
	if len(principals) == 0 || len(principals) > 200 {
		return nil, fmt.Errorf("%w: principals must contain 1-200 items", ErrInvalidConfig)
	}
	var response struct {
		Items []PrincipalDescription `json:"items"`
	}
	err := client.post(ctx, client.runtimePath()+"/directory/describe", map[string]any{"tenantId": strings.TrimSpace(tenantID), "principals": principals}, &response)
	return response.Items, err
}

// DirectoryEvents 从游标 after 之后读取目录变更（保留 30 天），limit 最大 500。
// 游标过期返回 Reason 为 CURSOR_EXPIRED 的 APIError，应用应全量重建相关数据。
func (client *Client) DirectoryEvents(ctx context.Context, tenantID, after string, limit int) (DirectoryEventPage, error) {
	query := url.Values{}
	if after != "" {
		query.Set("after", after)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	var response DirectoryEventPage
	err := client.directory(ctx, tenantID, "/directory/events", query, &response)
	if err == nil && response.NextCursor == "" {
		response.NextCursor = after
	}
	return response, err
}

var principalAppIDPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{1,30}[a-z0-9])?-[a-z0-9]{5}$`)

// Principal 是解析后的主体。ID 对 user、org、group、role 是十进制 ID，对 app 是应用 ID，对 tenant 为空。
type Principal struct {
	Type            string
	ID              string
	IncludeChildren bool
}

// ParsePrincipal 解析主体写法：user:N、org:N、org:N/*、group:N、role:N、tenant、app:<appId>。
// N 必须是不带前导零、不超过 int64 的正十进制数；写法区分大小写，不允许空白。
func ParsePrincipal(value string) (Principal, bool) {
	if value == "tenant" {
		return Principal{Type: "tenant"}, true
	}
	kind, rest, found := strings.Cut(value, ":")
	if !found {
		return Principal{}, false
	}
	switch kind {
	case "app":
		return Principal{Type: "app", ID: rest}, principalAppIDPattern.MatchString(rest)
	case "org":
		children := strings.HasSuffix(rest, "/*")
		id := strings.TrimSuffix(rest, "/*")
		return Principal{Type: "org", ID: id, IncludeChildren: children}, validPrincipalID(id)
	case "user", "group", "role":
		return Principal{Type: kind, ID: rest}, validPrincipalID(rest)
	}
	return Principal{}, false
}

func validPrincipalID(value string) bool {
	if value == "" || value[0] == '0' || len(value) > 19 || !asciiDigits(value) {
		return false
	}
	id, err := strconv.ParseInt(value, 10, 64)
	return err == nil && id > 0
}

// ValidExceptPrincipal 判断主体能否出现在数据授权的 except 中：只允许 org、org/*、group、user。
func ValidExceptPrincipal(value string) bool {
	principal, ok := ParsePrincipal(value)
	return ok && (principal.Type == "org" || principal.Type == "group" || principal.Type == "user")
}

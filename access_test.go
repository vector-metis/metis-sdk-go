package metis

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// accessFixture 是公开契约 fixtures/access.json 的副本，所有语言 SDK 必须通过同一组用例。
type accessFixture struct {
	Access AppAccess `json:"access"`
	Can    []struct {
		Name     string `json:"name"`
		Key      string `json:"key"`
		Expected bool   `json:"expected"`
	} `json:"can"`
	Scope []struct {
		Name     string    `json:"name"`
		Key      string    `json:"key"`
		Expected DataScope `json:"expected"`
	} `json:"scope"`
	ScopeAllows []struct {
		Name        string    `json:"name"`
		Scope       DataScope `json:"scope"`
		OwnerUserID *string   `json:"ownerUserId"`
		OwnerOrgID  *string   `json:"ownerOrgId"`
		UserID      string    `json:"userId"`
		Expected    bool      `json:"expected"`
	} `json:"scopeAllows"`
	GrantMatches []struct {
		Name     string    `json:"name"`
		Grant    DataGrant `json:"grant"`
		Now      time.Time `json:"now"`
		Expected bool      `json:"expected"`
	} `json:"grantMatches"`
	HighestLevel []struct {
		Name     string      `json:"name"`
		Levels   []string    `json:"levels"`
		Now      time.Time   `json:"now"`
		Grants   []DataGrant `json:"grants"`
		Expected string      `json:"expected"`
	} `json:"highestLevel"`
	ParsePrincipal []struct {
		Input           string `json:"input"`
		Valid           bool   `json:"valid"`
		Type            string `json:"type"`
		ID              string `json:"id"`
		IncludeChildren bool   `json:"includeChildren"`
	} `json:"parsePrincipal"`
	ValidExcept []struct {
		Input    string `json:"input"`
		Expected bool   `json:"expected"`
	} `json:"validExcept"`
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func TestAccessFixtures(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "access.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture accessFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	access := fixture.Access
	for _, item := range fixture.Can {
		if got := Can(access, item.Key); got != item.Expected {
			t.Errorf("Can %s = %v", item.Name, got)
		}
	}
	for _, item := range fixture.Scope {
		if got := Scope(access, item.Key); !reflect.DeepEqual(got, item.Expected) {
			t.Errorf("Scope %s = %+v, want %+v", item.Name, got, item.Expected)
		}
	}
	for _, item := range fixture.ScopeAllows {
		if got := ScopeAllows(item.Scope, deref(item.OwnerUserID), deref(item.OwnerOrgID), item.UserID); got != item.Expected {
			t.Errorf("ScopeAllows %s = %v", item.Name, got)
		}
	}
	for _, item := range fixture.GrantMatches {
		if got := GrantMatches(item.Grant, access.Principals, item.Now); got != item.Expected {
			t.Errorf("GrantMatches %s = %v", item.Name, got)
		}
	}
	for _, item := range fixture.HighestLevel {
		if got := HighestLevel(item.Grants, access.Principals, item.Levels, item.Now); got != item.Expected {
			t.Errorf("HighestLevel %s = %q", item.Name, got)
		}
	}
	for _, item := range fixture.ParsePrincipal {
		got, ok := ParsePrincipal(item.Input)
		if ok != item.Valid || ok && (got.Type != item.Type || got.ID != item.ID || got.IncludeChildren != item.IncludeChildren) {
			t.Errorf("ParsePrincipal %q = %+v %v", item.Input, got, ok)
		}
	}
	for _, item := range fixture.ValidExcept {
		if got := ValidExceptPrincipal(item.Input); got != item.Expected {
			t.Errorf("ValidExceptPrincipal %q = %v", item.Input, got)
		}
	}
}

func TestAccessCacheAndDirectory(t *testing.T) {
	requests := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		key := request.Method + " " + request.URL.Path
		requests[key]++
		switch key {
		case "GET /api/runtime/v1/apps/caller-a7x2m/users/84/access":
			if request.URL.Query().Get("tenant_id") != "42" {
				t.Fatalf("tenant = %q", request.URL.RawQuery)
			}
			_, _ = writer.Write([]byte(`{"userId":"84","tenantId":"42","permissions":["ticket.view"],"scopes":{"ticket.view":{"orgIds":["12"]}},"principals":["user:84"],"revision":"3"}`))
		case "POST /api/runtime/v1/apps/caller-a7x2m/access:batch":
			body, _ := io.ReadAll(request.Body)
			if !strings.Contains(string(body), `"userIds":["85"]`) {
				t.Fatalf("batch body = %s", body)
			}
			_, _ = writer.Write([]byte(`{"items":[{"userId":"85","tenantId":"42","permissions":[],"principals":["user:85"]}]}`))
		case "POST /api/runtime/v1/apps/caller-a7x2m/directory/describe":
			_, _ = writer.Write([]byte(`{"items":[{"principal":"org:12/*","valid":true,"type":"org","id":"12","name":"研发部","includeChildren":true},{"principal":"user:9","valid":false}]}`))
		case "GET /api/runtime/v1/apps/caller-a7x2m/directory/events":
			if request.URL.Query().Get("after") == "1-0" {
				writer.WriteHeader(http.StatusGone)
				_, _ = writer.Write([]byte(`{"reason":"CURSOR_EXPIRED","message":"cursor expired"}`))
				return
			}
			_, _ = writer.Write([]byte(`{"events":[{"id":"5-0","kind":"member.added","userId":"84"}],"nextCursor":"5-0"}`))
		case "GET /api/runtime/v1/apps/caller-a7x2m/directory/organizations":
			writer.WriteHeader(http.StatusForbidden)
			_, _ = writer.Write([]byte(`{"reason":"DIRECTORY_ACCESS_DISABLED","message":"disabled"}`))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	client, err := New(Config{PlatformEndpoint: server.URL, AppID: "caller-a7x2m", AppToken: "app-token", Environment: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	access, err := client.Access(ctx, "84", "42", false)
	if err != nil || !Can(access, "ticket.view") || !ScopeAllows(Scope(access, "ticket.view"), "", "12", "84") {
		t.Fatalf("access = %+v, %v", access, err)
	}
	if _, err := client.Access(ctx, "84", "42", false); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Access(ctx, "84", "42", true); err != nil {
		t.Fatal(err)
	}
	if count := requests["GET /api/runtime/v1/apps/caller-a7x2m/users/84/access"]; count != 2 {
		t.Fatalf("access requests = %d, want 2 (cache + refresh)", count)
	}
	if items, err := client.AccessMany(ctx, []string{"85"}, "42"); err != nil || len(items) != 1 {
		t.Fatalf("batch = %+v, %v", items, err)
	}
	if _, err := client.Access(ctx, "85", "42", false); err != nil || requests["GET /api/runtime/v1/apps/caller-a7x2m/users/85/access"] != 0 {
		t.Fatalf("batch result not cached: %v", err)
	}
	if _, err := client.Access(ctx, "x", "42", false); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("invalid id err = %v", err)
	}
	described, err := client.Describe(ctx, "42", []string{"org:12/*", "user:9"})
	if err != nil || len(described) != 2 || described[0].Name != "研发部" || !described[0].IncludeChildren || described[1].Valid {
		t.Fatalf("describe = %+v, %v", described, err)
	}
	page, err := client.DirectoryEvents(ctx, "42", "", 100)
	if err != nil || page.NextCursor != "5-0" || page.Events[0].Kind != "member.added" {
		t.Fatalf("events = %+v, %v", page, err)
	}
	var apiError *APIError
	if _, err := client.DirectoryEvents(ctx, "42", "1-0", 0); !errors.As(err, &apiError) || apiError.Reason != "CURSOR_EXPIRED" {
		t.Fatalf("expired err = %v", err)
	}
	if _, err := client.Organizations(ctx, "42"); !errors.As(err, &apiError) || apiError.Reason != "DIRECTORY_ACCESS_DISABLED" {
		t.Fatalf("disabled err = %v", err)
	}
}

# Changelog

## 0.6.0

- 增加应用权限（平台 ADR-0094）：`Access`、`AccessMany` 读取用户的功能权限、数据范围和主体展开，缓存 30 秒，`refresh` 强制读取。
- 增加判断函数 `Can`、`Scope`、`ScopeAllows`、`GrantMatches`、`HighestLevel`、`ParsePrincipal`、`ValidExceptPrincipal`，与其它语言 SDK 共用公开契约 `fixtures/access.json`。
- 增加组织目录 `Organizations`、`OrganizationMembers`、`Groups`、`GroupMembers`、`SearchDirectory`、`Leads`、`Subordinates`、`Describe` 和目录变更事件 `DirectoryEvents`。
- `User` 增加用户所属组织、用户组和职务。

## 0.5.0

- 增加 `VerifyIdentityToken`，校验浏览器 SDK `Metis.auth.login()` 取得的平台身份令牌。
- 增加 `GetUser`，读取可使用本应用的用户当前资料及其在指定租户中的角色。

## 0.4.7

- 增加 `ListCapabilities` 和 `ReadSkillFile`，读取当前 service 可见的 MCP/Skill 目录与文件。
- 增加 `CallPlatformMCPTool`，统一调用平台 MCP 的 `search`、`describe`、`call_tool` 和 `read_skill_file`。
- Runtime capability 的 ID、文件大小和其它原始 `int64/uint64` 字段继续按 ProtoJSON 字符串处理。

## 0.4.5

- 将 Runtime Config 原始 protobuf `int64/uint64` 字段统一按字符串处理。
- 删除全局数字字符串猜测转换，补充大整数回归测试和协议注释。

## 0.4.6

- 发布验证固定到 Go 1.26.10，避开标准库证书校验安全公告。

## 0.4.0

- 用 `RuntimeConfig` 统一读取当前 service 的 settings、models、storage、tenant、features 和 revision。
- 删除已废弃的 `ListRuntimeModels` 及旧 Runtime Model API 路由。
- 增加 `METIS_SERVICE_NAME` 和完整 RuntimeModel 展示、能力、状态字段。

## 0.3.2

- CI 使用 Go 1.26.x 运行安全扫描，避免旧标准库公告阻塞 SDK 发布。

## 0.3.1

- 增加 `ListRuntimeModels`，读取当前应用已绑定模型 slot 的展示元数据和非敏感能力字段。

## 0.3.0

- 增加平台用户、应用外部用户和其它用户三类模型用量归因构造器。
- 增加 `ModelConfig.NewRequest`，统一携带模型插槽 API Key 和互斥归因头。

## 0.2.0

- 强类型重构 `ModelConfig`，彻底移除弱类型 `Values` 字典。
- 增加模型特性与卡片参数属性：`SupportsVision`, `SupportsThinking`, `SupportsTools`, `ContextWindow`, `MaxInputTokens`, `MaxOutputTokens`, `Dimensions`, `Normalized`。
- 增加批量模型枚举 `Models(modelType)` 与安全探活 `TryModel(slot)` API。

## 0.1.1

- 暴露依赖版本、制品 SHA、直接依赖标记、可用性和解析诊断字段。

## 0.1.0

- 首次公开发布。
## Unreleased

- Expose dependency version, package SHA, directness, availability and resolution diagnostics.

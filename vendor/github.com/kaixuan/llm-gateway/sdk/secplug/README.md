# `sdk/secplug`（安全插件共享契约）

## 定位
定义 `llm-gateway-go` 内置默认标准安全插件与外部独立安全插件共同遵守的接口契约（`secplug-v1`），
并作为 `llm-gateway-go/security/kernel` 的唯一共享词汇与裁决来源。

## 当前内容
- 类型：`EnforcementPoint`（P0–P7）、`Profile`（default/bank）、`Action`（allow/redact/block/route_local/alert_only）、
  `DataAccess`（none/metadata/redacted/plaintext）、`TrustDomain`（in_process/same_host/internal_net/external）、
  `FailurePolicy`（fail_closed/fail_open/fallback_builtin）、`PluginKind`（含 session_service）、
  `Meta`、`Verdict`、`AuditEvent`、`TextView`。
- 伴随清单：`SecurityManifest`（`security.json`）与 `Validate(profile)`；
  `ValidateDataBoundary` 统一校验 `plaintext` / `network_egress` / `trust_domain` 边界。
- 插件接口：`Classifier`、`Redactor`、`InputGuard`、`ToolGuard`、`PolicyDecider`、`EgressCatalog`、
  `OutputGuard`、`Restorer`、`AuditSink`、`KeyProvider`。
- 仲裁：`Resolver`（内置/外置覆盖、优先级、银行画像签名与健康门禁）、`RegistrationEligible`、
  `RouteLocalAllowed`、`DecideFailure`（`Resolver.HandleFailure` 与安全内核共用同一实现）。

## 使用方
- `llm-gateway-go/security/kernel`：类型别名、`ValidatePluginAccess`、`HandleFailure`、`route_local` 门槛与
  注册门禁均委托本包。
- `llm-gateway-go/plugin-runtime`：`LoadManifest` 加载同目录 `security.json` 并调用
  `SecurityManifest.Validate` 与 manifest 一致性校验（`plugin_id` / `capability_id`）。
- `cmd/gateway-cli validate`：通过同一 `LoadManifest` 加载链校验，CLI 与运行时同门。

详细背景：
- `docs/design/plugin-architecture/plugin-integration-refactor-and-bank-security-2026-12-18.md` §5.4
- `docs/design/plugin-architecture/plugin-standalone-projects-and-structure-2026-12-18.md` §3

package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
)

// ★ 2026-12-26（第七轮批判式审计轮 R7-1 / R7-2）★：**控制面 PUT 的局部更新语义**。
//
//	根因：legacy 的 `PUT /mcp/control/tools/{name}` 与
//	  `PUT /mcp/control/adapters/{name}` 用**值类型**（`Tool` / `Adapter`）
//	  解码请求体 ⇒ **未出现的字段 = Go 零值 = 覆盖为空**
//	  ⇒ 一次「只改 description」的 PUT 会把其余字段**静默清空**。
//
//	实测（PROBE-R7-E / PROBE-R7-F）：
//	· 工具：`sensitivity:"high"` + `require_approval:true` 的高敏工具
//	  ⇒ PUT 只带 `description` ⇒ **审批闸被击穿**
//	  ⇒ 不带审批凭据即可调用（实测 status=200，且真调到上游）。
//	· 适配器：`endpoint` ⇒ 空串（调用直接 502 `unsupported protocol scheme ""`）、
//	  `auth_mode` ⇒ 空串（出站**不再带凭据头**，凭据却仍留在 Store ⇒ 凭据黑洞）、
//	  `capability` / `visibility` / `teams` / `sensitivity` 全被清空。
//
//	★ 既定契约（不是「设计如此」）：
//	· `docs/mcp-gateway/04-operations.md`：「在路径后追加 `/{id}` 可 PUT
//	  **局部更新**（200）」，且 `providers` 集合的更新行为明写「**可改
//	  `description`**」⇒ 只带 description 的 PUT **不得**动别的字段。
//	· 仓内**已有一份正确实现**：`managedInput`（`mcp/managed.go`）用
//	  **指针字段**（`*string` / `*bool`）实现局部更新（nil = 不改）。
//	  ⇒ legacy 路径应当**同款**。
//
//	修法：用指针字段的 patch 结构体解码 ⇒ 「没传」与「传了零值」可区分
//	  ⇒ 未传的字段**保留原值**，传了的**才覆盖**。
//	  枚举字段（visibility / sensitivity / class）**仍要校验**
//	  （`POST` 侧已校验，`PUT` 侧此前完全跳过 ⇒ 非法值可落库）。

// 控制面 PUT 路径的枚举校验错误。
var (
	errInvalidVisibility  = errors.New("visibility must be one of private/team/public")
	errInvalidSensitivity = errors.New("sensitivity must be one of read/write/high")
	errInvalidToolClass   = errors.New("class must be one of read/write/llm")
)

// toolPatch 是 `PUT /mcp/control/tools/{name}` 的**局部更新**请求体。
//
// ★ 所有字段都是指针 ⇒ nil 表示「本次不修改该字段」。
// ★ `Enabled` 用 *bool ⇒ 显式 `false` 仍能关闭工具（不会被当成「没传」）。
type toolPatch struct {
	Description     *string          `json:"description"`
	RawName         *string          `json:"raw_name"`
	InputSchema     *json.RawMessage `json:"input_schema"`
	Visibility      *Visibility      `json:"visibility"`
	Teams           *[]string        `json:"teams"`
	Sensitivity     *Sensitivity     `json:"sensitivity"`
	Class           *ToolClass       `json:"class"`
	AllowedParams   *[]string        `json:"allowed_params"`
	RequireApproval *bool            `json:"require_approval"`
	AgentID         *string          `json:"agent_id"`
	Enabled         *bool            `json:"enabled"`
	Group           *string          `json:"group"`
	RateLimitPerMin *int             `json:"rate_limit_per_min"`
}

// apply 把 patch 叠到已有工具上（未出现的字段保留原值）。
func (p toolPatch) apply(existing Tool) (Tool, error) {
	out := existing
	if p.Description != nil {
		out.Description = *p.Description
	}
	if p.RawName != nil {
		out.RawName = *p.RawName
	}
	if p.InputSchema != nil {
		out.InputSchema = *p.InputSchema
	}
	if p.Visibility != nil {
		if !p.Visibility.ValidVisibility() {
			return out, errInvalidVisibility
		}
		out.Visibility = *p.Visibility
	}
	if p.Teams != nil {
		out.Teams = *p.Teams
	}
	if p.Sensitivity != nil {
		if !p.Sensitivity.ValidSensitivity() {
			return out, errInvalidSensitivity
		}
		out.Sensitivity = *p.Sensitivity
	}
	if p.Class != nil {
		if !p.Class.ValidToolClass() {
			return out, errInvalidToolClass
		}
		out.Class = *p.Class
	}
	if p.AllowedParams != nil {
		out.AllowedParams = *p.AllowedParams
	}
	if p.RequireApproval != nil {
		out.RequireApproval = *p.RequireApproval
	}
	if p.AgentID != nil {
		out.AgentID = *p.AgentID
	}
	if p.Enabled != nil {
		out.Enabled = *p.Enabled
	}
	if p.Group != nil {
		out.Group = *p.Group
	}
	if p.RateLimitPerMin != nil {
		out.RateLimitPerMin = *p.RateLimitPerMin
	}
	return out, nil
}

// adapterPatch 是 `PUT /mcp/control/adapters/{name}` 的**局部更新**请求体。
//
// ★ 2026-12-26（第七轮批判式审计轮 R7-12）★：**字段必须与 `Adapter` 全集对齐**。
//
//	根因：R7-2 的 patch 结构体**漏掉了 `Adapter` 的一部分字段**
//	⇒ 那部分字段**永远改不了**（PUT 请求体里带了也被**静默丢弃**）
//	⇒ ⇒ 运维改不动 ACL（`allowed_users` / `denied_users` …）
//	⇒ 改不动超时（`timeout_ms`）／并发（`max_concurrent`）／限流
//	（`rate_limit_per_min`）⇒ ⇒ 「局部更新」只覆盖了**一部分字段**
//	⇒ ⇒ **同一个「修复只覆盖了一个面」的病**（前六轮的共性）。
//
//	实测 PROBE-R7-Q（逐字段比对 `Adapter` 的 JSON 标签 vs patch 的 JSON 标签）：
//	漏掉 11 个可写字段：`allowed_users` / `allowed_orgs` / `allowed_tenants` /
//	`denied_users` / `denied_orgs` / `denied_tenants` / `timeout_ms` /
//	`max_concurrent` / `rate_limit_per_min` / `manual`。
//	（另 4 个是**故意**不可写：`name` / `tenant_id` / `created_at` /
//	`updated_at` —— 由服务端决定，不该由请求体携带。）
//
//	实测 PROBE-R7-R（端到端）：带 `allowed_users=[alice]` 的适配器
//	⇒ PUT `{"allowed_users":["bob"],"timeout_ms":1234,...}` ⇒ **200**
//	⇒ 但库里 `allowed_users=[alice]`、`timeout_ms=0` ⇒ **静默丢弃**。
//
//	★ 对照 HEAD（本轮修复前）：那时 PUT 是**值类型**解码 ⇒ ACL **能**被改
//	（代价是其余字段被清空）⇒ ⇒ **R7-2 修好了「清空」，却引入了「改不了」**
//	⇒ 两条缺陷的**交集**才是正确行为：既能改 ACL，又不清空其余字段。
//
//	修法：补齐全部可写字段（指针形态 ⇒ nil = 不改）。
//	★ `Manual` 也补上：它是 registry 同步的「人工已设」标记
//	（`mcp/registrysync.go`：已人工设的字段**不被**联邦同步覆盖）
//	⇒ 运维需要能**显式**置位/清位它。
type adapterPatch struct {
	ProviderName    *string            `json:"provider_name"`
	DisplayName     *string            `json:"display_name"`
	Description     *string            `json:"description"`
	Instructions    *string            `json:"instructions"`
	UseCases        *[]string          `json:"use_cases"`
	Tags            *[]string          `json:"tags"`
	Work            *[]string          `json:"work"`
	Endpoint        *string            `json:"endpoint"`
	ProtocolVersion *string            `json:"protocol_version"`
	Headers         *map[string]string `json:"headers"`
	AuthMode        *string            `json:"auth_mode"`
	Labels          *map[string]string `json:"labels"`
	Capability      *string            `json:"capability"`
	Visibility      *Visibility        `json:"visibility"`
	Teams           *[]string          `json:"teams"`
	OrgID           *string            `json:"org_id"`
	AllowedUsers    *[]string          `json:"allowed_users"`
	AllowedOrgs     *[]string          `json:"allowed_orgs"`
	AllowedTenants  *[]string          `json:"allowed_tenants"`
	DeniedUsers     *[]string          `json:"denied_users"`
	DeniedOrgs      *[]string          `json:"denied_orgs"`
	DeniedTenants   *[]string          `json:"denied_tenants"`
	Sensitivity     *Sensitivity       `json:"sensitivity"`
	Enabled         *bool              `json:"enabled"`
	Manual          *bool              `json:"manual"`
	TimeoutMS       *int               `json:"timeout_ms"`
	MaxConcurrent   *int               `json:"max_concurrent"`
	RateLimitPerMin *int               `json:"rate_limit_per_min"`
}

// apply 把 patch 叠到已有适配器上（未出现的字段保留原值）。
func (p adapterPatch) apply(existing Adapter) (Adapter, error) {
	out := existing
	if p.ProviderName != nil {
		out.ProviderName = *p.ProviderName
	}
	if p.DisplayName != nil {
		out.DisplayName = *p.DisplayName
	}
	if p.Description != nil {
		out.Description = *p.Description
	}
	if p.Instructions != nil {
		out.Instructions = *p.Instructions
	}
	if p.UseCases != nil {
		out.UseCases = *p.UseCases
	}
	if p.Tags != nil {
		out.Tags = *p.Tags
	}
	if p.Work != nil {
		out.Work = *p.Work
	}
	if p.Endpoint != nil {
		out.Endpoint = *p.Endpoint
	}
	if p.ProtocolVersion != nil {
		out.ProtocolVersion = *p.ProtocolVersion
	}
	if p.Headers != nil {
		out.Headers = *p.Headers
	}
	if p.AuthMode != nil {
		out.AuthMode = *p.AuthMode
	}
	if p.Labels != nil {
		out.Labels = *p.Labels
	}
	if p.Capability != nil {
		out.Capability = *p.Capability
	}
	if p.Visibility != nil {
		out.Visibility = *p.Visibility
	}
	if p.Teams != nil {
		out.Teams = *p.Teams
	}
	if p.OrgID != nil {
		out.OrgID = *p.OrgID
	}
	if p.AllowedUsers != nil {
		out.AllowedUsers = *p.AllowedUsers
	}
	if p.AllowedOrgs != nil {
		out.AllowedOrgs = *p.AllowedOrgs
	}
	if p.AllowedTenants != nil {
		out.AllowedTenants = *p.AllowedTenants
	}
	if p.DeniedUsers != nil {
		out.DeniedUsers = *p.DeniedUsers
	}
	if p.DeniedOrgs != nil {
		out.DeniedOrgs = *p.DeniedOrgs
	}
	if p.DeniedTenants != nil {
		out.DeniedTenants = *p.DeniedTenants
	}
	if p.Sensitivity != nil {
		out.Sensitivity = *p.Sensitivity
	}
	if p.Enabled != nil {
		out.Enabled = *p.Enabled
	}
	if p.Manual != nil {
		out.Manual = *p.Manual
	}
	if p.TimeoutMS != nil {
		out.TimeoutMS = *p.TimeoutMS
	}
	if p.MaxConcurrent != nil {
		out.MaxConcurrent = *p.MaxConcurrent
	}
	if p.RateLimitPerMin != nil {
		out.RateLimitPerMin = *p.RateLimitPerMin
	}
	return out, nil
}

// ★ 2026-12-26（第七轮批判式审计轮 R7-3）★：**控制面请求体上限**。
//
//	根因：数据面（`mcp/server.go`）用 `MaxBodyBytes`（默认 1 MiB）显式拒绝
//	  超限请求（413 + -32004），而**控制面**的 9 处 `json.NewDecoder(r.Body)`
//	  **没有任何上限** ⇒ 一个 8 MiB 的 `description` 就能被整份存进注册面
//	  （实测 PROBE-R7-G：POST 8 MiB ⇒ 201，随后 GET 回 8.3 MB）。
//
//	★ 既有同款实现：受管资源写入面（`mcp/managed_control.go`）已经用
//	  `http.MaxBytesReader(w, r.Body, 64<<10)` ⇒ **控制面内部本来就该有上限**，
//	  只是 legacy 路径漏了。
//
//	修法：控制面写路径统一走 `decodeControlBody` ⇒ 复用
//	  `http.MaxBytesReader`（超限时**连接层**即拒绝，不把超限体读进内存）
//	  ＋ 与数据面同口径的 413 语义。
const controlMaxBodyBytes = 64 << 10

// decodeControlBody 解码控制面请求体，并施加请求体上限。
//
// ★ 返回 `http.StatusRequestEntityTooLarge` 表示**超限**（调用方据此回 413）。
func decodeControlBody(w http.ResponseWriter, r *http.Request, dst any) (int, error) {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, controlMaxBodyBytes))
	if err := d.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge, tooLarge
		}
		return http.StatusBadRequest, err
	}
	return 0, nil
}

// agentPatch 是 `PUT /mcp/control/agents/{id}` 的**局部更新**请求体。
//
// 与 toolPatch/adapterPatch 同口径：所有字段都是指针 ⇒ nil 表示「本次不改」；
// ID / TenantID / CreatedAt 不可变，UpdatedAt 由服务端刷新。
type agentPatch struct {
	Name         *string   `json:"name"`
	Description  *string   `json:"description"`
	SystemPrompt *string   `json:"system_prompt"`
	Model        *string   `json:"model"`
	AllowedTools *[]string `json:"allowed_tools"`
	KeyIDs       *[]string `json:"key_ids"`
	Enabled      *bool     `json:"enabled"`
}

func (p agentPatch) apply(existing Agent) (Agent, error) {
	out := existing
	if p.Name != nil {
		if *p.Name == "" {
			return out, errors.New("name is required")
		}
		out.Name = *p.Name
	}
	if p.Description != nil {
		out.Description = *p.Description
	}
	if p.SystemPrompt != nil {
		out.SystemPrompt = *p.SystemPrompt
	}
	if p.Model != nil {
		out.Model = *p.Model
	}
	if p.AllowedTools != nil {
		out.AllowedTools = *p.AllowedTools
	}
	if p.KeyIDs != nil {
		out.KeyIDs = *p.KeyIDs
	}
	if p.Enabled != nil {
		out.Enabled = *p.Enabled
	}
	return out, nil
}

// skillPatch 是 `PUT /mcp/control/skills/{id}` 的**局部更新**请求体。
//
// 与 agentPatch 同口径：nil = 不改；ID / TenantID / CreatedAt 不可变。
type skillPatch struct {
	Name        *string          `json:"name"`
	Description *string          `json:"description"`
	Manifest    *json.RawMessage `json:"manifest"`
	Tools       *[]string        `json:"tools"`
	Entry       *string          `json:"entry"`
	Enabled     *bool            `json:"enabled"`
}

func (p skillPatch) apply(existing Skill) (Skill, error) {
	out := existing
	if p.Name != nil {
		if *p.Name == "" {
			return out, errors.New("name is required")
		}
		out.Name = *p.Name
	}
	if p.Description != nil {
		out.Description = *p.Description
	}
	if p.Manifest != nil {
		out.Manifest = *p.Manifest
	}
	if p.Tools != nil {
		out.Tools = *p.Tools
	}
	if p.Entry != nil {
		out.Entry = *p.Entry
	}
	if p.Enabled != nil {
		out.Enabled = *p.Enabled
	}
	return out, nil
}

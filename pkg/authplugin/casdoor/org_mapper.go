package casdoor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	casdoorsdk "github.com/casdoor/casdoor-go-sdk/casdoorsdk"
)

// OrgMappingSource 定义组织映射的数据源。
type OrgMappingSource string

const (
	// OrgMappingSourceAffiliation 使用 Casdoor User.Affiliation 字段映射。
	OrgMappingSourceAffiliation OrgMappingSource = "affiliation"

	// OrgMappingSourceTag 使用 Casdoor User.Tag 字段映射。
	OrgMappingSourceTag OrgMappingSource = "tag"

	// OrgMappingSourceType 使用 Casdoor User.Type 字段映射。
	OrgMappingSourceType OrgMappingSource = "type"

	// OrgMappingSourceManual 表示不自动映射，由管理界面手动分配。
	OrgMappingSourceManual OrgMappingSource = "manual"

	// OrgMappingSourceDisabled 表示禁用组织映射（使用本地原生组织管理）。
	OrgMappingSourceDisabled OrgMappingSource = "disabled"
)

// OrgMapperConfig 组织映射器配置。
type OrgMapperConfig struct {
	// Enabled 是否启用 Casdoor 组织映射（false = 使用本地原生组织管理）。
	Enabled bool

	// Source 映射数据源（affiliation/tag/type/manual/disabled）。
	Source OrgMappingSource

	// FailOpen 映射失败时是否放行登录（true = 放行但不设置 org_id；false = 拒绝登录）。
	FailOpen bool
}

// DefaultOrgMapperConfig 返回默认配置（禁用映射，使用本地原生管理）。
func DefaultOrgMapperConfig() *OrgMapperConfig {
	return &OrgMapperConfig{
		Enabled:  false,
		Source:   OrgMappingSourceDisabled,
		FailOpen: true,
	}
}

// OrgMapper 负责将 Casdoor 用户映射到本地业务组织。
//
// ★ 设计原则：
//
//  1. **配置驱动**：通过 Config.Enabled 和 Config.Source 控制映射行为。
//  2. **Fail-open**：映射失败时默认放行登录（不设置 org_id），不阻断用户体验。
//  3. **审计日志**：所有映射决策（成功/失败/跳过）都留日志，可追溯。
//  4. **零 DDL 升级**：映射规则存储在既有表（casdoor_org_mapping）或配置文件。
//
// ★ 映射流程（Enabled=true 时）：
//
//  1. 根据 Source 从 Casdoor User 提取映射键（Affiliation/Tag/Type）；
//  2. 查询 casdoor_org_mapping 表获取本地 org_code；
//  3. 根据 org_code 查询 organizations 表获取 org_id；
//  4. 返回 org_id（找不到 → 0 / nil）。
//
// ★ Fail-open 语义：
//
//   - Enabled=false → 返回 nil（调用方不更新 users.org_id）
//   - 映射键为空 → 记 INFO 日志，返回 nil
//   - 映射规则不存在 → 记 INFO 日志，返回 nil
//   - 本地组织不存在 → 记 WARN 日志，FailOpen=true 返回 nil，false 返回 error
type OrgMapper struct {
	db     DB
	config *OrgMapperConfig
}

// NewOrgMapper 创建组织映射器。
func NewOrgMapper(db DB, config *OrgMapperConfig) *OrgMapper {
	if config == nil {
		config = DefaultOrgMapperConfig()
	}
	return &OrgMapper{
		db:     db,
		config: config,
	}
}

// MapUserToOrg 将 Casdoor 用户映射到本地组织 ID。
//
// 返回：
//   - orgID > 0：成功映射到本地组织
//   - orgID = 0, err = nil：未启用映射 / 映射键为空 / 映射规则不存在（fail-open）
//   - orgID = 0, err != nil：映射失败且 FailOpen=false
func (m *OrgMapper) MapUserToOrg(ctx context.Context, user *casdoorsdk.User, tenantID string) (int, error) {
	// ── 未启用映射 ──────────────────────────────────────────
	if !m.config.Enabled || m.config.Source == OrgMappingSourceDisabled {
		slog.Debug("casdoor org mapping: disabled, skip",
			"username", user.Name,
			"tenant_id", tenantID)
		return 0, nil
	}

	// ── 手动分配模式 ────────────────────────────────────────
	if m.config.Source == OrgMappingSourceManual {
		slog.Debug("casdoor org mapping: manual mode, skip auto-mapping",
			"username", user.Name,
			"tenant_id", tenantID)
		return 0, nil
	}

	return m.resolveOrgIDByKey(ctx, tenantID, user.Name, m.extractMappingKey(user))
}

// MapDirectoryUserToOrg 把目录同步视角的 DirectoryUser 按与 MapUserToOrg 相同的
// 配置与规则解析为本地组织 ID（供目录同步在「新建」本地镜像行时写 org_id）。
//
// 返回语义与 MapUserToOrg 完全一致（orgID>0 成功；0/nil fail-open；0/err 且
// FailOpen=false）。目录同步写入前由 resolveOrgIDByKey 的查询保证 org 属于同一
// 租户且 enabled=TRUE（与登录物化同口径）。
func (m *OrgMapper) MapDirectoryUserToOrg(ctx context.Context, u DirectoryUser, tenantID string) (int, error) {
	if !m.config.Enabled || m.config.Source == OrgMappingSourceDisabled {
		slog.Debug("casdoor org mapping: disabled, skip",
			"username", u.Name,
			"tenant_id", tenantID)
		return 0, nil
	}
	if m.config.Source == OrgMappingSourceManual {
		slog.Debug("casdoor org mapping: manual mode, skip auto-mapping",
			"username", u.Name,
			"tenant_id", tenantID)
		return 0, nil
	}
	return m.resolveOrgIDByKey(ctx, tenantID, u.Name, directoryMappingKey(u, m.config.Source))
}

// directoryMappingKey 按配置的 Source 从目录同步用户提取映射键（与
// extractMappingKey 的 SDK 字段一一对应：affiliation/tag/type）。
func directoryMappingKey(u DirectoryUser, source OrgMappingSource) string {
	switch source {
	case OrgMappingSourceAffiliation:
		return u.Affiliation
	case OrgMappingSourceTag:
		return u.Tag
	case OrgMappingSourceType:
		return u.UserType
	default:
		return ""
	}
}

// resolveOrgIDByKey 按 (tenant, mapping_key, source_type) 查 casdoor_org_mapping 规则，
// 再按 (tenant, code, enabled) 解析本地 organizations.id。两个查询都把租户与
// enabled 条件写进 WHERE ⇒ 跨租户 / 停用组织不会被映射。规则不存在/键为空按
// fail-open 返回 (0, nil)；本地组织不存在时依 FailOpen 决定返回 nil 或 error。
func (m *OrgMapper) resolveOrgIDByKey(ctx context.Context, tenantID, username, mappingKey string) (int, error) {
	if mappingKey == "" {
		slog.Info("casdoor org mapping: mapping key is empty, skip",
			"username", username,
			"tenant_id", tenantID,
			"source", m.config.Source)
		return 0, nil
	}

	var orgCode string
	err := m.db.QueryRow(ctx, `
		SELECT local_org_code
		FROM casdoor_org_mapping
		WHERE tenant_id = $1
		  AND mapping_key = $2
		  AND source_type = $3
		  AND enabled = TRUE
		LIMIT 1
	`, tenantID, mappingKey, string(m.config.Source)).Scan(&orgCode)
	if err != nil {
		// 映射规则不存在（最常见情况）→ fail-open
		slog.Info("casdoor org mapping: rule not found (fail-open)",
			"username", username,
			"tenant_id", tenantID,
			"source", m.config.Source,
			"mapping_key", mappingKey,
			"error", err)
		return 0, nil
	}

	var orgID int
	err = m.db.QueryRow(ctx, `
		SELECT id
		FROM organizations
		WHERE tenant_id = $1
		  AND code = $2
		  AND enabled = TRUE
		LIMIT 1
	`, tenantID, orgCode).Scan(&orgID)
	if err != nil {
		// 本地组织不存在 → 记 WARN（配置不一致）
		slog.Warn("casdoor org mapping: local org not found",
			"username", username,
			"tenant_id", tenantID,
			"org_code", orgCode,
			"mapping_key", mappingKey,
			"error", err)

		if m.config.FailOpen {
			// Fail-open：放行登录/同步，不设置 org_id
			return 0, nil
		}
		return 0, fmt.Errorf("casdoor org mapping: local org %q not found for tenant %q", orgCode, tenantID)
	}

	slog.Info("casdoor org mapping: mapped user to org",
		"username", username,
		"tenant_id", tenantID,
		"source", m.config.Source,
		"mapping_key", mappingKey,
		"org_code", orgCode,
		"org_id", orgID)

	return orgID, nil
}

// extractMappingKey 根据配置的 Source 从 Casdoor User 提取映射键。
func (m *OrgMapper) extractMappingKey(user *casdoorsdk.User) string {
	if user == nil {
		return ""
	}

	switch m.config.Source {
	case OrgMappingSourceAffiliation:
		return user.Affiliation
	case OrgMappingSourceTag:
		return user.Tag
	case OrgMappingSourceType:
		return user.Type
	default:
		return ""
	}
}

// ErrOrgMappingNotFound 表示未找到组织映射规则。
var ErrOrgMappingNotFound = errors.New("casdoor: org mapping rule not found")

// ErrLocalOrgNotFound 表示本地组织不存在。
var ErrLocalOrgNotFound = errors.New("casdoor: local organization not found")

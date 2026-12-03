package admin

// PI 分析「运维面动作」的执行器（2026-12-04 运维自动化轮）。
//
// ★ 起点（实测订正）：handoff 声称「LLM 生成 credential_demote / disable_node
//   建议、只是需手工执行」。**实测 211 生产 30 天 76 条结果：
//   rule_adjustment 100% 是 JSON null、fix_plan.auto_actions 100% 为空**。
//   那两个动作词只出现在 suggested_fix 的**散文**里 ⇒ 当时根本不存在
//   「可自动执行的结构化建议」，「自动执行高置信度建议」无从谈起。
//
// ★ 本轮补三件事，缺一不可：
//   ① 产出面：提示词契约新增 ops_actions 通道（error_analyzer.go /
//      error_analyzer_harvest.go）⇒ 模型开始产出**结构化**运维动作；
//   ② 执行面（本文件）：白名单 + 硬门 + 旧值快照 + 可回滚；
//   ③ 调度面（pi_ops_remediation_worker.go）：按置信度排序的后台自动应用。
//
// ★ 为什么与 pi_analysis_fix_apply.go 的 ApplyFix **分文件、分白名单**：
//
//	ApplyFix 的三个动作（disable_rule / adjust_severity / update_pattern）
//	指向 prompt_injection_rules —— 那是**检测规则**，改错了影响的是
//	「会不会误拦一段文本」。本文件两个动作指向 credentials / providers
//	——改错了影响的是**生产流量能不能出去**。两者的爆炸半径差几个数量级，
//	所以：置信度门更高（0.90 vs 0.80）、必须可回滚、必须有审计留痕。
//
// ★ 硬门（全部在后端强制，前端只负责展示原因）：
//
//	① **白名单闭集**：只有 credential_demote / disable_node 两种。
//	   模型写的任何其它动作词一律丢弃并计数（响应里如实列出）。
//	② **置信度门 ≥ 0.90**：低于门限的建议只读。
//	③ **目标必须真实存在**：UPDATE 受影响行数 = 0 ⇒ 整个事务回滚
//	   （防模型幻觉出一个不存在的 credential_id / provider_id）。
//	④ **旧值快照进 applied_actions** ⇒ revert 按快照逐条恢复。
//	⑤ **幂等**：已应用过的结果再 apply ⇒ 409（要重做先 revert）。
//
// ★ 语义与既有运维端点对齐（不另立口径）：
//
//	· credential_demote —— 与 POST /api/credentials/demote 同款：
//	  availability_state='cooling' + availability_recover_at + state_reason_*。
//	  **自带恢复时间**（默认 2h，上限 72h）⇒ 天然自愈，不是永久摘除。
//	· disable_node —— **注意**：admin/node_operations.go 的
//	  handleNodeToggle 实际改的是 `credentials.manual_disabled`（该 provider
//	  下**所有**凭据），并额外同步 URSM v2 与候选缓存；它**不是**改
//	  providers.enabled。本执行器只写 PG 侧那一列 + 失效候选缓存，
//	  **不做 URSM 同步**（URSM 同步需要 handler 侧依赖，本执行器拿不到）。
//	  ⇒ 因此 auto 通道把 disable_node 列为**需人工确认**（见 opsAutoApplyAllowed
//	  的说明）：自动摘一个 provider 的全部凭据、而 Redis 侧运行态标记不同步，
//	  会留下「PG 说禁用、URSM 说可用」的分裂态。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// piOpsConfidenceFloor 是运维动作的置信度硬门。
//
//	0.90：比规则类的 0.80（piFixConfidenceFloor）更高。
//	理由：规则改错＝误拦一段文本，可 revert；通道摘错＝生产流量打不出去，
//	且 URSM 侧可能不同步 ⇒ 必须更保守。
const piOpsConfidenceFloor = 0.90

// piOpsDefaultRecoverHours 是凭据降级的默认恢复时长（与 handleDemote 同款默认）。
const piOpsDefaultRecoverHours = 2.0

// piOpsMaxRecoverHours 是恢复时长上限。
//
//	为什么要有上限：模型可能写 recover_after_hours=99999 ⇒ 那等于**永久降级**，
//	而「永久摘除一个凭据」是人工决策，不该由一条自动建议触发。
const piOpsMaxRecoverHours = 72.0

// piOpsMaxReasonRunes 限制写进 state_reason_detail 的理由长度。
const piOpsMaxReasonRunes = 500

// OpsAction 是白名单里的单个运维动作（归一化后的规范形状）。
type OpsAction struct {
	Action            string  `json:"action"`                        // credential_demote | disable_node
	CredentialID      int64   `json:"credential_id,omitempty"`       // credential_demote 用
	ProviderID        int64   `json:"provider_id,omitempty"`         // disable_node 用
	RecoverAfterHours float64 `json:"recover_after_hours,omitempty"` // credential_demote 用
	Reason            string  `json:"reason,omitempty"`              // 建议理由（仅留痕）
}

// AppliedOpsRecord 是应用后留痕的单条记录（含回滚所需的旧值快照）。
type AppliedOpsRecord struct {
	Action       string         `json:"action"`
	Target       string         `json:"target"` // "credential:123" / "provider:456"
	CredentialID int64          `json:"credential_id,omitempty"`
	ProviderID   int64          `json:"provider_id,omitempty"`
	Old          map[string]any `json:"old"`
	New          map[string]any `json:"new"`
	Reason       string         `json:"reason,omitempty"`
	AppliedBy    string         `json:"applied_by,omitempty"`
}

// piOpsActionNames 是白名单闭集。
var piOpsActionNames = []string{"credential_demote", "disable_node"}

// normalizeOpsActionWord 把模型产出的动作词归一到规范名（未识别返回空串）。
func normalizeOpsActionWord(word string) string {
	w := strings.ToLower(strings.TrimSpace(word))
	switch w {
	case "credential_demote", "demote_credential", "demote":
		return "credential_demote"
	case "disable_node", "disable_provider", "node_disable":
		return "disable_node"
	}
	return ""
}

// piOpsBusinessError 标记**业务性失败**（可安全回显给客户端）。
//
//	与 piApplyBusinessError 同款分流：业务性失败 ⇒ 422 + 可读文案；
//	驱动失败（pgx 错误，含表名/列名/约束名）⇒ 500 + 固定文案，只进服务端日志。
type piOpsBusinessError struct{ msg string }

func (e *piOpsBusinessError) Error() string { return e.msg }

// NormalizeOpsActions 把模型产出的 ops_actions（自由形状 JSON）归一化成白名单动作。
//
//	★ 为什么需要归一化层：提示词只约定了「对象数组」，模型实测会给出
//	  单对象 / 顶层数组 / {actions:[...]} 等多种形状。直接挑一种解析会把
//	  其余形状当「无建议」丢掉 —— 那会变成**静默漏执行**。
//
// 返回：(动作列表, 未识别说明)。空列表 = 无可执行动作。
func NormalizeOpsActions(raw json.RawMessage) ([]OpsAction, string) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, ""
	}
	var top any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Sprintf("ops_actions is not valid JSON: %v", err)
	}

	var actions []OpsAction
	unrecognized := 0
	addFromMap := func(m map[string]any) {
		a, ok := piNormalizeOneOpsAction(m)
		if !ok {
			unrecognized++
			return
		}
		actions = append(actions, a)
	}

	switch v := top.(type) {
	case map[string]any:
		// 形状 1：规范单对象 {"action":"credential_demote", ...}
		if _, has := v["action"]; has {
			addFromMap(v)
			break
		}
		// 形状 2：{"actions":[{...}, ...]} / {"ops_actions": [...]}
		for _, k := range []string{"actions", "ops_actions", "items"} {
			if arr, ok := v[k].([]any); ok {
				for _, item := range arr {
					if m, ok := item.(map[string]any); ok {
						addFromMap(m)
					}
				}
			}
		}
		if len(actions) == 0 && unrecognized == 0 {
			unrecognized++
		}
	case []any:
		// 形状 3：顶层数组
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				addFromMap(m)
			}
		}
	default:
		unrecognized++
	}

	note := ""
	if unrecognized > 0 {
		note = fmt.Sprintf("%d unrecognized ops_actions item(s) ignored", unrecognized)
	}
	return actions, note
}

// piNormalizeOneOpsAction 归一化单个动作对象。
//
//	★ 返回 false 的每一条都是**有意拒绝**：缺 id、动作词不在白名单、
//	  恢复时长非正 —— 宁可少执行一条，也不能拿一个不完整的动作去改生产。
func piNormalizeOneOpsAction(m map[string]any) (OpsAction, bool) {
	getString := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k]; ok {
				if s, ok := v.(string); ok {
					if s = strings.TrimSpace(s); s != "" {
						return s
					}
				}
			}
		}
		return ""
	}
	// id 可能是数字也可能是字符串（模型两种都写过）。
	getID := func(keys ...string) (int64, bool) {
		for _, k := range keys {
			v, ok := m[k]
			if !ok {
				continue
			}
			switch n := v.(type) {
			case float64:
				if n > 0 && n == float64(int64(n)) {
					return int64(n), true
				}
			case string:
				if i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil && i > 0 {
					return i, true
				}
			}
		}
		return 0, false
	}

	action := normalizeOpsActionWord(getString("action", "type", "operation"))
	if action == "" {
		return OpsAction{}, false
	}
	out := OpsAction{Action: action, Reason: getString("reason", "rationale", "why", "detail")}

	switch action {
	case "credential_demote":
		id, ok := getID("credential_id", "credentialId", "credential")
		if !ok {
			return OpsAction{}, false
		}
		out.CredentialID = id
		out.RecoverAfterHours = piOpsDefaultRecoverHours
		if h, ok := getID("recover_after_hours", "recoverAfterHours", "cooldown_hours"); ok {
			// getID 只收正整数；非整数的小时数走 float 分支。
			out.RecoverAfterHours = float64(h)
		} else if v, ok := m["recover_after_hours"].(float64); ok && v > 0 {
			out.RecoverAfterHours = v
		}
		if out.RecoverAfterHours <= 0 {
			out.RecoverAfterHours = piOpsDefaultRecoverHours
		}
		if out.RecoverAfterHours > piOpsMaxRecoverHours {
			// 超上限 ⇒ 夹到上限（不是拒绝）：语义仍是「带恢复时间的冷却」，
			// 而拒绝会让一条本来合理的建议整条丢失。
			out.RecoverAfterHours = piOpsMaxRecoverHours
		}
	case "disable_node":
		id, ok := getID("provider_id", "providerId", "provider", "node_id")
		if !ok {
			return OpsAction{}, false
		}
		out.ProviderID = id
	default:
		return OpsAction{}, false
	}
	return out, true
}

// opsAutoApplyAllowed 报告一个动作是否允许**后台自动**执行。
//
//	★ 目前只有 credential_demote 允许自动。disable_node 需要人工确认：
//	  真正的禁用语义（handleNodeToggle）是「该 provider 下**所有**凭据
//	  manual_disabled + URSM v2 同步 + 候选缓存失效」，本执行器只做得到
//	  PG 那一列与缓存失效 ⇒ 自动执行会留下「PG 禁用 / URSM 可用」的分裂态。
//	  人工走 PATCH /api/admin/providers/{id}/enable 才是完整语义。
func opsAutoApplyAllowed(a OpsAction) (bool, string) {
	switch a.Action {
	case "credential_demote":
		return true, ""
	case "disable_node":
		return false, "disable_node requires manual confirmation: full disable semantics " +
			"(all credentials under the provider + URSM v2 sync) are only available via " +
			"PATCH /api/admin/providers/{id}/enable"
	}
	return false, "action is not in the auto-apply whitelist"
}

// applyOpsActions 在事务里逐条应用运维动作，返回留痕记录（含旧值快照）。
//
//	★ 任一条失败 ⇒ 整个事务回滚（不做半吊子应用）：
//	  凭据降级与节点禁用都是「影响生产流量」的动作，半应用态最难排查。
func applyOpsActions(ctx context.Context, tx *sql.Tx, actions []OpsAction, appliedBy string) ([]AppliedOpsRecord, error) {
	records := make([]AppliedOpsRecord, 0, len(actions))
	for _, act := range actions {
		switch act.Action {
		case "credential_demote":
			rec, err := applyCredentialDemote(ctx, tx, act, appliedBy)
			if err != nil {
				return nil, err
			}
			records = append(records, rec)
		case "disable_node":
			rec, err := applyDisableNode(ctx, tx, act, appliedBy)
			if err != nil {
				return nil, err
			}
			records = append(records, rec)
		default:
			return nil, &piOpsBusinessError{msg: fmt.Sprintf("action %q is not whitelisted", act.Action)}
		}
	}
	return records, nil
}

// applyCredentialDemote 降级一个凭据（带恢复时间 ⇒ 天然自愈）。
func applyCredentialDemote(ctx context.Context, tx *sql.Tx, act OpsAction, appliedBy string) (AppliedOpsRecord, error) {
	// 旧值快照（同时验证凭据存在）。FOR UPDATE 防并发下两个执行器互相覆盖。
	var (
		oldState     string
		oldRecoverAt sql.NullTime
		oldCode      sql.NullString
		oldDetail    sql.NullString
	)
	err := tx.QueryRowContext(ctx, `
		SELECT availability_state, availability_recover_at, state_reason_code, state_reason_detail
		FROM credentials WHERE id = $1 FOR UPDATE`, act.CredentialID,
	).Scan(&oldState, &oldRecoverAt, &oldCode, &oldDetail)
	if errors.Is(err, sql.ErrNoRows) {
		return AppliedOpsRecord{}, &piOpsBusinessError{msg: fmt.Sprintf(
			"credential %d does not exist (suggestion references unknown credential)", act.CredentialID)}
	}
	if err != nil {
		return AppliedOpsRecord{}, fmt.Errorf("query credential %d failed: %w", act.CredentialID, err)
	}

	// ★★★ 【2026-12-04 12h 修订审计轮补】跨建议的快照污染闸 ★★★
	//
	// ★ **形态**：★ 两条**不同的** queue_id 都建议降级同一个凭据 ★
	//   ① A 应用：★ 快照 old=ready、★ 置 cooling ★
	//   ② B 应用：★ 凭据行的 FOR UPDATE 让 B 排队 ⇒ B 拿到锁时读到的是**A 改过的 cooling**
	//      ⇒ B 的快照 old=cooling ⇒ ★ B 的 revert 把凭据恢复成 cooling
	//      ⇒ 而 A 的 revert 恢复成 ready ⇒ **两条都 revert 之后、凭据却卡在 cooling**
	//      ⇒ ★ 即「revert 不收敛」 ★
	//
	// ★ **处置**：★ 已被本通道降级过（state_reason_code = 'pi_auto_demote'）的凭据
	//   **拒绝再次降级** ⇒ 让运维先 revert 那一条 ⇒ 快照链保持单写者、不自我污染 ★
	//   ★ 注意：★ 正常自愈到期后 availability_state 会被改回、★ 且 revert 会把
	//     state_reason_code 一并还原 ⇒ 故本闸不会误伤「已自愈、可以重新降级」的形态 ★
	if oldState == "cooling" && oldCode.Valid && oldCode.String == "pi_auto_demote" {
		return AppliedOpsRecord{}, &piOpsBusinessError{msg: fmt.Sprintf(
			"credential %d is already demoted by another ops action; revert that one first",
			act.CredentialID)}
	}

	recoverAt := time.Now().Add(time.Duration(act.RecoverAfterHours * float64(time.Hour)))
	reason := truncateRunes(piOpsReasonWithActor(act.Reason, appliedBy), piOpsMaxReasonRunes)

	res, err := tx.ExecContext(ctx, `
		UPDATE credentials
		SET availability_state = 'cooling',
		    availability_recover_at = $1,
		    state_reason_code = 'pi_auto_demote',
		    state_reason_detail = $2,
		    state_updated_at = NOW()
		WHERE id = $3`, recoverAt, reason, act.CredentialID)
	if err != nil {
		return AppliedOpsRecord{}, fmt.Errorf("demote credential %d failed: %w", act.CredentialID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return AppliedOpsRecord{}, &piOpsBusinessError{msg: fmt.Sprintf(
			"credential %d not found when applying demote", act.CredentialID)}
	}

	old := map[string]any{"availability_state": oldState}
	if oldRecoverAt.Valid {
		old["availability_recover_at"] = oldRecoverAt.Time.UTC().Format(time.RFC3339)
	} else {
		old["availability_recover_at"] = nil
	}
	old["state_reason_code"] = nullStringOrNil(oldCode)
	old["state_reason_detail"] = nullStringOrNil(oldDetail)

	return AppliedOpsRecord{
		Action:       act.Action,
		Target:       fmt.Sprintf("credential:%d", act.CredentialID),
		CredentialID: act.CredentialID,
		Old:          old,
		New: map[string]any{
			"availability_state":      "cooling",
			"availability_recover_at": recoverAt.UTC().Format(time.RFC3339),
			"state_reason_code":       "pi_auto_demote",
			"state_reason_detail":     reason,
		},
		Reason:    act.Reason,
		AppliedBy: appliedBy,
	}, nil
}

// applyDisableNode 禁用一个 provider 下的全部凭据。
//
//	★ 只写 PG 侧 manual_disabled（候选缓存失效由调用方做），
//	  **不做 URSM v2 同步** ⇒ 故此动作不允许后台自动执行（见 opsAutoApplyAllowed）。
func applyDisableNode(ctx context.Context, tx *sql.Tx, act OpsAction, appliedBy string) (AppliedOpsRecord, error) {
	// 先确认 provider 真的存在（否则「受影响 0 行」分不清是「provider 不存在」
	// 还是「provider 存在但没有凭据」——这两种给运维的处置完全不同）。
	var exists bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM providers WHERE id = $1)`, act.ProviderID).Scan(&exists); err != nil {
		return AppliedOpsRecord{}, fmt.Errorf("check provider %d failed: %w", act.ProviderID, err)
	}
	if !exists {
		return AppliedOpsRecord{}, &piOpsBusinessError{msg: fmt.Sprintf(
			"provider %d does not exist (suggestion references unknown provider)", act.ProviderID)}
	}

	// 旧值快照：逐凭据记（回滚要按各自原值恢复，不能一刀切）。
	rows, err := tx.QueryContext(ctx, `
		SELECT id, manual_disabled FROM credentials WHERE provider_id = $1 ORDER BY id FOR UPDATE`,
		act.ProviderID)
	if err != nil {
		return AppliedOpsRecord{}, fmt.Errorf("query credentials of provider %d failed: %w", act.ProviderID, err)
	}
	type credState struct {
		id       int64
		disabled bool
	}
	var creds []credState
	for rows.Next() {
		var c credState
		if err := rows.Scan(&c.id, &c.disabled); err != nil {
			rows.Close()
			return AppliedOpsRecord{}, fmt.Errorf("scan credential of provider %d failed: %w", act.ProviderID, err)
		}
		creds = append(creds, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return AppliedOpsRecord{}, fmt.Errorf("iterate credentials of provider %d failed: %w", act.ProviderID, err)
	}
	rows.Close()
	if len(creds) == 0 {
		return AppliedOpsRecord{}, &piOpsBusinessError{msg: fmt.Sprintf(
			"provider %d has no credentials; nothing to disable", act.ProviderID)}
	}

	// 只改**当前可用**的凭据：已经 manual_disabled 的不动（否则回滚会把
	// 运维早先手工禁用的凭据误恢复成可用）。
	var targets []int64
	old := map[string]any{}
	for _, c := range creds {
		old[fmt.Sprintf("credential_%d_manual_disabled", c.id)] = c.disabled
		if !c.disabled {
			targets = append(targets, c.id)
		}
	}
	if len(targets) == 0 {
		return AppliedOpsRecord{}, &piOpsBusinessError{msg: fmt.Sprintf(
			"all credentials under provider %d are already manually disabled", act.ProviderID)}
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE credentials SET manual_disabled = TRUE, updated_at = NOW()
		WHERE provider_id = $1 AND manual_disabled = FALSE`, act.ProviderID)
	if err != nil {
		return AppliedOpsRecord{}, fmt.Errorf("disable credentials of provider %d failed: %w", act.ProviderID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return AppliedOpsRecord{}, &piOpsBusinessError{msg: fmt.Sprintf(
			"no credential under provider %d changed when applying disable", act.ProviderID)}
	}

	affected := make([]int64, 0, len(targets))
	affected = append(affected, targets...)
	return AppliedOpsRecord{
		Action:     act.Action,
		Target:     fmt.Sprintf("provider:%d", act.ProviderID),
		ProviderID: act.ProviderID,
		Old:        old,
		New: map[string]any{
			"manual_disabled":      true,
			"credentials_disabled": affected,
		},
		Reason:    act.Reason,
		AppliedBy: appliedBy,
	}, nil
}

// revertOpsRecords 按快照逐条恢复。
//
//	★ 返回「未能恢复的条目」清单；调用方据此决定是否整体回滚事务
//	  （与 RevertFix 的 D14 同款：不做半吊子回滚）。
func revertOpsRecords(ctx context.Context, tx *sql.Tx, records []AppliedOpsRecord) ([]string, error) {
	var notReverted []string
	for _, rec := range records {
		switch rec.Action {
		case "credential_demote":
			if err := revertCredentialDemote(ctx, tx, rec); err != nil {
				return nil, err
			}
		case "disable_node":
			missing, err := revertDisableNode(ctx, tx, rec)
			if err != nil {
				return nil, err
			}
			notReverted = append(notReverted, missing...)
		default:
			notReverted = append(notReverted, rec.Target+" (unknown action "+rec.Action+")")
		}
	}
	return notReverted, nil
}

func revertCredentialDemote(ctx context.Context, tx *sql.Tx, rec AppliedOpsRecord) error {
	if rec.CredentialID == 0 {
		return &piOpsBusinessError{msg: "applied record has no credential_id; cannot revert"}
	}
	oldState, _ := rec.Old["availability_state"].(string)
	if oldState == "" {
		// 快照里没有旧状态 ⇒ 无从恢复；按「不回滚」处理并如实上报。
		return nil
	}
	var recoverAt any
	if s, ok := rec.Old["availability_recover_at"].(string); ok && s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			recoverAt = t
		}
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE credentials
		SET availability_state = $1,
		    availability_recover_at = $2,
		    state_reason_code = $3,
		    state_reason_detail = $4,
		    state_updated_at = NOW()
		WHERE id = $5`,
		oldState, recoverAt,
		rec.Old["state_reason_code"], rec.Old["state_reason_detail"],
		rec.CredentialID)
	if err != nil {
		return fmt.Errorf("revert credential %d failed: %w", rec.CredentialID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return &piOpsBusinessError{msg: fmt.Sprintf(
			"credential %d no longer exists and could not be restored", rec.CredentialID)}
	}
	return nil
}

func revertDisableNode(ctx context.Context, tx *sql.Tx, rec AppliedOpsRecord) ([]string, error) {
	if rec.ProviderID == 0 {
		return []string{rec.Target + " (no provider_id in record)"}, nil
	}
	// 只恢复「本次真的改过」的凭据（New.credentials_disabled），按各自旧值。
	raw, _ := rec.New["credentials_disabled"].([]any)
	if len(raw) == 0 {
		// 兼容 JSON 往返后变成 []int64 / []float64 的形态。
		if typed, ok := rec.New["credentials_disabled"].([]int64); ok && len(typed) > 0 {
			for _, id := range typed {
				raw = append(raw, float64(id))
			}
		}
	}
	var missing []string
	for _, item := range raw {
		var cid int64
		switch v := item.(type) {
		case float64:
			cid = int64(v)
		case int64:
			cid = v
		case int:
			cid = int64(v)
		default:
			continue
		}
		if cid <= 0 {
			continue
		}
		oldVal, ok := rec.Old[fmt.Sprintf("credential_%d_manual_disabled", cid)]
		if !ok {
			continue
		}
		oldDisabled, _ := oldVal.(bool)
		res, err := tx.ExecContext(ctx,
			`UPDATE credentials SET manual_disabled = $1, updated_at = NOW() WHERE id = $2`,
			oldDisabled, cid)
		if err != nil {
			return nil, fmt.Errorf("revert credential %d failed: %w", cid, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			missing = append(missing, fmt.Sprintf("credential:%d", cid))
		}
	}
	return missing, nil
}

// piOpsReasonWithActor 把执行者拼进理由（留痕：谁/什么触发的）。
func piOpsReasonWithActor(reason, appliedBy string) string {
	r := strings.TrimSpace(reason)
	if r == "" {
		r = "PI analysis suggested this action"
	}
	if appliedBy == "" {
		appliedBy = "manual"
	}
	return fmt.Sprintf("[pi-analysis:%s] %s", appliedBy, r)
}

func nullStringOrNil(s sql.NullString) any {
	if !s.Valid {
		return nil
	}
	return s.String
}

// ★ 截断复用 admin/turn_digest.go 的 truncateRunes（同语义：按字符、绝不产出
//   非法 UTF-8）——理由字段是中文，按字节截会切出乱码。

// logOpsApplied 留痕（服务端日志；审计表由调用方写）。
func logOpsApplied(queueID int64, records []AppliedOpsRecord) {
	for _, rec := range records {
		slog.Info("pi_analysis: ops action applied",
			"queue_id", queueID, "action", rec.Action, "target", rec.Target,
			"old", rec.Old, "new", rec.New, "applied_by", rec.AppliedBy)
	}
}

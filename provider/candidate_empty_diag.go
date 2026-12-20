// provider/candidate_empty_diag.go —— ★「候选为空」时的**归因**诊断（2026-11-12 48h 审计第五轮）
//
// # 为什么要有这个文件
//
// ★ 现象（211 真机 6h 窗取证）：`/v1/audio/transcriptions` 35 次 503，日志里只有
// ★ `[candidate_diag] db_empty {plan_count:0, candidate_count:0}` —— ★ 这条信号
// ★ **无法区分**下面两种完全不同、处置方式也完全不同的局面：
//
// ★① **模型没有登记**（真·没这个模型）⇒ 处置＝登记模型/换模型名；
// ★② **模型登记了、但候选被状态闸滤空** ⇒ 处置＝**把那批凭据/供应商的状态打开**。
//
// ★ 实测踩到的是②：whisper ASR 的 offer 在 `model_offers` 里**有**（canonical_id 3346055），
// ★ 但它挂的凭据 `credentials.status='disabled'`（**遗留 v1 健康列**，2026-11-05 写的，
// ★ 当前状态机 `lifecycle_status='active'` / `health_status` 另说）
// ★ ⇒ 候选 SQL 的 `COALESCE(c.status,'active') = 'active'` 把它滤掉
// ★ ⇒ 上游 whisper-cpp **其实活着**（192.168.31.13:8081 实测可达），
// ★ ★ 但运维在日志里只看到「db_empty」⇒ **无法定位到真正的开关**。
//
// ★⇒ 本文件把「空」的**归因**做成一次**只在空路径发生**的查询：
// ★⇒ 代价只付在已经失败的时候（成功路径零开销），收益＝日志直接给出可执行结论。
//
// # 口径（必须与 provider/client.go 的候选 SQL 逐条对齐）
//
// ★ 这里数的是「**同一条模型、同一批状态闸**」下的分流计数：
// ★ `offers_total` 是**忽略状态闸**的模型级 offer 数（= 模型登记了没有）；
// ★ 后面每个 `blocked_*` 是**被哪一道闸滤掉的**。
// ★ ★★ 因此本文件**不是**新的一套口径：闸的集合与顺序取自候选 SQL 本身（见下方注释），
// ★ ★★ 口径分叉的风险＝「诊断说滤掉了、实际没滤」⇒ ★ 故这里逐条写出闸，
// ★ ★★ 且**只统计本模型自己的 offer**，不引入新语义。
package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kaixuan/llm-gateway-go/internal/probeerrclass"
)

// EmptyCandidateBreakdown 是「候选为空」的**分流归因**。
//
// ★ 每个字段都是「被该闸滤掉的 offer 数」；`OffersTotal` 是模型级 offer 总数
// （= 忽略全部状态闸时的候选上限）。
type EmptyCandidateBreakdown struct {
	// OffersTotal：模型登记了多少 offer（忽略全部状态闸）。
	OffersTotal int
	// BlockedByCredentialStatus：被 `credentials.status` 闸滤掉
	// （遗留 v1 健康列；仓内另有 5 处查询用 `status IN ('active','cooling','degraded')`
	//  当作可用 ⇒ 此闸比仓内其它口径**更严**）。
	BlockedByCredentialStatus int
	// BlockedByCredentialManualDisabled：被 `credentials.manual_disabled` 闸滤掉
	// （2026-11-12 批判审计 P2 补：候选 SQL 有此闸而诊断漏数 ⇒ 该闸单独
	//  触发时旧版报「状态闸全开 ⇒ 状态不是原因」——恰是要消灭的误导形态）。
	BlockedByCredentialManualDisabled int
	// BlockedByCredentialLifecycle：被 `credentials.lifecycle_status` 闸滤掉。
	BlockedByCredentialLifecycle int
	// BlockedByCredentialQuota：被 `credentials.quota_state` 闸滤掉。
	BlockedByCredentialQuota int
	// BlockedByProviderDisabled：被 `providers.enabled/manual_disabled` 闸滤掉。
	BlockedByProviderDisabled int
	// BlockedByProviderTenant：被 `providers.tenant_id` 闸滤掉
	// （2026-11-12 批判审计 P2 补：候选 SQL 限定 `p.tenant_id=$2` 而诊断
	//  无租户谓词 ⇒ 计数跨租户）。
	BlockedByProviderTenant int
	// BlockedByUnavailableReason：被 `model_offers.unavailable_reason LIKE 'manual%'` 闸滤掉。
	BlockedByUnavailableReason int
	// BlockedByCredentialMissing：凭据行不存在/被删（LEFT JOIN 为空）。
	BlockedByCredentialMissing int

	// ★★★ 以下 6 个字段是 2026-12-09「Orca 大量请求失败」事故轮补齐的闸 ★★★
	//
	// ★ 补它们的理由（**实测**：211 真库 claude-sonnet-5-5 的 13 条 offer）：
	// ★ 旧口径只统计 8 道闸 ⇒ 4 条**本来健康**的 offer 被「绑定级瞬时冷却」
	// ★ （cmb.available=FALSE + unavailable_reason='auto_concurrent'）挡住这件事，
	// ★ 旧口径**一条都没数到** ⇒ 归因报「配额耗尽 6 条 ⇒ 处置：充值/解封」，
	// ★ 而真相是「上游 503 触发的 5 分钟可自愈冷却」⇒ **归因把运维引向了错误的动作**。
	// ★ 补齐后同一场景报「4 条被瞬时冷却挡住（可自愈，重试有效）」。

	// BlockedByCredentialAvailabilityState：被 `credentials.availability_state` 闸滤掉
	//（视图口径：`c.availability_state = 'ready'` 才可路由 ⇒ cooling /
	//  rate_limited / auth_failed / unreachable / suspended 全部挡住）。
	BlockedByCredentialAvailabilityState int
	// BlockedByCredentialHealth：被 `credentials.health_status` 闸滤掉
	//（视图口径：`COALESCE(c.health_status,'unknown') IN ('healthy','unknown')`）。
	BlockedByCredentialHealth int
	// BlockedByModelUnavailable：被 `provider_models.available` 闸滤掉
	//（视图口径：`pm.available = TRUE`）。
	BlockedByModelUnavailable int
	// BlockedByBindingUnavailable：被 **绑定级** 不可用挡住
	//（`cmb.available=FALSE` 且**不是**瞬时冷却那几种原因）。
	//
	// ★ 为什么与「瞬时冷却」分开计数：绑定不可用有两种截然不同的性质 ——
	// ★ ① 瞬时冷却（auto_concurrent / auto_rate_limit / auto_stream_timeout /
	// ★    auto_no_available_channel）：**可自愈**，几分钟后自己回来 ⇒ 重试有效；
	// ★ ② 其余（auto_probe_model_binding / probe_http_503 / manual-*）：
	// ★    要人处理 ⇒ 重试无效。
	// ★ 混在一起计数会把「等 5 分钟就好」说成「要人工修复」。
	BlockedByBindingUnavailable int
	// BlockedByNodeProbeFailed：被 node_probe 闸滤掉（直连探测失败且未到重试时间）。
	//
	// ★★ 2026-12-15：它是**瞬时 + 永久之和**（两个子字段的总和）★★
	//
	// ★ 本字段的**语义**（总数）**逐字不变** ⇒ 既有日志、既有运维口径、
	// ★ 既有测试全部不受影响 ★ ⇒ 只有**新增**两个子字段做分族。
	//
	// ★ 为什么要分族（**211 生产库只读实测**）：
	//
	//	★ 当前生效的 node_probe 闸（last_direct_ok=FALSE 且 next_retry_at>now()）
	//	  共 1,418 行 ⇒ 其中**瞬时族**（429/timeout/network/5xx）约 1,140 行
	//	  （**80%**）、永久族（401/403/404/410/402）约 200 行。
	//	★ 而旧口径把**整个**闸判成「重试没用」（provider_disabled 桶）⇒
	//	  那 80% 的**会自愈**的失败被说成「永远不会好」⇒ **事实错误**。
	//
	// ★⇒ 分族后：瞬时族 ⇒ 客户端令牌 `upstream_temporarily_unavailable`
	// ★⇒ 503 + Retry-After + retryable=true（重试有效）；
	// ★⇒ 永久族 ⇒ 维持既有 `provider_disabled`（重试没用）。
	BlockedByNodeProbeFailed int
	// BlockedByNodeProbeTransient：node_probe 闸里**会自愈**的那部分
	//（瞬时族：限流 / 超时 / 网络 / 5xx / 上游过载）。
	//
	// ★ 判据的**单一事实源**＝ internal/probeerrclass（探针错误码的
	// ★ 瞬时/永久分族）⇒ SQL 侧由它渲染成 IN 列表 + 5xx 前缀臂
	// ★ ⇒ **不手写第二份名单**（那正是 L425 轮「手列名单总会漏族」的病根）。
	BlockedByNodeProbeTransient int
	// BlockedByNodeProbePermanent：node_probe 闸里**不会自愈**的那部分
	//（永久族：密钥吊销 401/403 / 模型下线 404/410 / 余额耗尽 402）。
	//
	// ★ 处置方向与瞬时族**严格相反**：这些要人去换密钥或改配置 ⇒
	// ★ 客户端令牌落既有 `provider_disabled` 桶（重试没用）。
	BlockedByNodeProbePermanent int
	// NodeProbeRecoverAtUnix：node_probe **瞬时**子族的**探针退避到期时刻**
	//（epoch 秒；0 = 本次没有可用的到期时刻）。
	//
	// ★ 用途：给客户端一个**具体的** Retry-After（「等探针退避到期后重试」）
	// ★ ⇒ 没有它，客户端只能盲猜（SDK 默认退避往往远短于真实退避 ⇒
	// ★ 客户端反复打进来，每次都撞在同一道闸上）。
	//
	// ★ 只取**仍在未来**的值（见 SQL 里的 FILTER）⇒ 宁可不给，也不给错值。
	NodeProbeRecoverAtUnix int64
	// BlockedByTransientCooldownOnly：**本来健康、只被瞬时冷却挡住**的 offer 数。
	//
	// ★ 这是本次「候选为空」的**直接原因**：这些 offer 在这次空之前是可路由的，
	// ★ 是上游 503 触发的绑定级冷却把它们临时摘掉了 ⇒ 等冷却结束即恢复。
	// ★ 与「结构性欠债」（配额耗尽/人工停用）**必须分开** —— 后者不解释一次
	// ★ **突发**中断，前者才解释。
	BlockedByTransientCooldownOnly int
	// BlockedByExpiredUnrecovered：**冷却已到期却仍未恢复**（搁浅绑定）的 offer 数。
	//
	// ★ 2026-12-09（L424 轮）补：此前这类行**既不算**「瞬时冷却」、**也不算**
	// ★ 「绑定级不可用」⇒ 归因**看不见它们** ⇒ 而客户端拿到的却是
	// ★ 「瞬时冷却 ⇒ 503 ＋ Retry-After ＋ 重试有效」的**错误引导**
	// ★ （它**不会**自行恢复：冷却到点只是「允许再探针」，探针成功才会翻回来）。
	BlockedByExpiredUnrecovered int
	// TransientCooldownRecoverAtUnix：上述瞬时冷却里**最晚**的恢复时刻
	//（epoch 秒；0 = 本次没有瞬时冷却）。
	//
	// ★ 用途：给客户端一个**具体的** Retry-After（秒）⇒ 客户端不必猜。
	TransientCooldownRecoverAtUnix int64
	// BlockedByCredentialCooling：**凭据级瞬时冷却**挡住的 offer 数
	//（credentials.availability_state ∈ cooling / rate_limited / unreachable）。
	//
	// ★ 2026-12-09（L426 轮）补：这三种状态是**网关自己会翻回 ready** 的那三种
	// （domains/credential/writer.go 的可用位复位路径、
	//  bg/credential_recovery.go 的恢复 tick 都只认这三种）⇒ 客户端该被告知
	// 「**会自行恢复、重试有效**」⇒ 客户端令牌与绑定级瞬时冷却**同一个**
	// （upstream_temporarily_unavailable）⇒ 503 ＋ Retry-After ＋ 可重试。
	//
	// ★ 旧口径把它并进 BlockedByCredentialAvailabilityState ⇒ 令牌
	// provider_disabled ⇒ 文案「重试没用」⇒ **事实错误**（211 真机实测：
	// 凭据 99023 在限流风暴里处于 rate_limited 且带分钟级 availability_recover_at）。
	BlockedByCredentialCooling int
}

// TransientCooldownRecoverAt 返回瞬时冷却的最晚恢复时刻（time.Time 形态；
// 本次没有瞬时冷却时返回零值）。
func (b EmptyCandidateBreakdown) TransientCooldownRecoverAt() time.Time {
	if b.TransientCooldownRecoverAtUnix <= 0 {
		return time.Time{}
	}
	return time.Unix(b.TransientCooldownRecoverAtUnix, 0).UTC()
}

// NodeProbeRecoverAt 返回 node_probe **瞬时**子族的探针退避到期时刻
// （time.Time 形态；本次没有可用的到期时刻时返回零值）。
//
// ★ 用途：给客户端一个**具体的** Retry-After ⇒ 它知道该等多久再重试
// ★（而不是盲目地短间隔重试、每次都撞在同一道闸上）。
func (b EmptyCandidateBreakdown) NodeProbeRecoverAt() time.Time {
	if b.NodeProbeRecoverAtUnix <= 0 {
		return time.Time{}
	}
	return time.Unix(b.NodeProbeRecoverAtUnix, 0).UTC()
}

// emptyCandidateGate 是一道状态闸在归因里的全部表述：分类、人读标签、
// 处置方向，以及**单闸独占时的整句**（逐字沿用 2026-11-12 版文案）。
type emptyCandidateGate struct {
	class  string
	label  string
	action string
	single func(offers, n int) string
}

// gates 按既有优先序返回**全部**闸（含计数为 0 的），调用方自行过滤。
//
// ★ 顺序是**刻意的**：先说「模型压根没登记」（那是根因），再说状态闸（那是
// 运维开关）；结构性的问题（凭据缺失 / 遗留 v1 健康列）排在运营开关之前。
// 多闸命中数**打平**时沿用这个顺序定主因。
func (b EmptyCandidateBreakdown) gates() []emptyCandidateGate {
	return []emptyCandidateGate{
		{CauseClassCredentialMissing, "已删除/缺失的凭据", "修绑或改绑该 offer",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条挂在已删除/缺失的凭据上 ⇒ 处置：修绑或改绑该 offer", offers, n)
			}},
		{CauseClassCredentialStatus, "credentials.status 闸", "核对并打开该凭据的 status",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条被 credentials.status 闸滤掉（遗留 v1 健康列，与 lifecycle_status/health_status 不同源）⇒ 处置：核对并打开该凭据的 status", offers, n)
			}},
		{CauseClassCredentialManualDisabled, "credentials.manual_disabled 闸", "解除该凭据的人工停用标记",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条被 credentials.manual_disabled 闸滤掉 ⇒ 处置：解除该凭据的人工停用标记", offers, n)
			}},
		{CauseClassCredentialLifecycle, "credentials.lifecycle_status 闸", "在凭据生命周期面启用/解除 retired",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条被 credentials.lifecycle_status 闸滤掉 ⇒ 处置：在凭据生命周期面启用/解除 retired", offers, n)
			}},
		{CauseClassCredentialQuota, "凭据配额态", "处置配额（充值/解封）",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条被凭据配额态滤掉 ⇒ 处置：处置配额（充值/解封）", offers, n)
			}},
		{CauseClassProviderDisabled, "供应商停用", "启用供应商/换供应商",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条的供应商被停用 ⇒ 处置：启用供应商/换供应商", offers, n)
			}},
		{CauseClassUnavailableReason, "model_offers.unavailable_reason(manual*) 下线", "解除该 offer 的人工下线标记",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条被 model_offers.unavailable_reason(manual*) 滤掉 ⇒ 处置：解除该 offer 的人工下线标记", offers, n)
			}},
		{CauseClassProviderTenant, "其他租户的供应商", "为当前租户登记模型/凭据，或核对请求租户",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条属于其他租户的供应商（候选 SQL 限定 p.tenant_id=$tenant）⇒ 处置：为当前租户登记模型/凭据，或核对请求租户", offers, n)
			}},
		// ★ 以下 5 道闸是 2026-12-09 事故轮补的：旧口径漏统计它们 ⇒ 归因把
		// ★ 「瞬时冷却」误报成「配额耗尽」。顺序接在既有 8 道之后 ⇒ 打平时
		// ★ 既有闸的主因地位不变（不破坏既有日志/测试的确定性）。
		{CauseClassCredentialAvailabilityState, "credentials.availability_state 闸", "恢复该凭据的可用态（cooling / suspended / auth_failed 等）",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条被 credentials.availability_state 闸滤掉（凭据不在 ready 态）⇒ 处置：恢复该凭据的可用态", offers, n)
			}},
		{CauseClassCredentialHealth, "credentials.health_status 闸", "复探该凭据并确认健康态",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条被 credentials.health_status 闸滤掉（health_status 不在 healthy/unknown）⇒ 处置：复探该凭据并确认健康态", offers, n)
			}},
		{CauseClassModelUnavailable, "provider_models.available 闸", "重新启用该模型条目",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条的模型条目本身不可用（provider_models.available=FALSE）⇒ 处置：重新启用该模型条目", offers, n)
			}},
		{CauseClassBindingUnavailable, "绑定级不可用（cmb.available）", "恢复该 (凭据,模型) 绑定或下线该 offer",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条的 (凭据,模型) 绑定处于不可用态（cmb.available=FALSE 且非瞬时冷却）⇒ 处置：恢复该绑定或下线该 offer", offers, n)
			}},
		// ★★★ 2026-12-15：node_probe 闸拆成**瞬时 / 永久**两个子族闸 ★★★
		//
		// ★ 为什么**拆掉**原来的总数闸（而不是三个并存）：
		// ★   总数闸与两个子族闸**并存** ⇒ 客户端会同时拿到
		// ★   「upstream_temporarily_unavailable（重试有效）」与
		// ★   「provider_disabled（重试没用）」**两个互相矛盾的令牌**
		// ★   （L426 轮为凭据冷却避免过这个坑：同一件事只进一个桶）。
		// ★   ⇒ 总数**只作为计数**保留（BlockedByNodeProbeFailed），
		// ★   **不作为闸**参与排名与令牌 ⇒ 不会产生矛盾令牌。
		//
		// ★ 瞬时子族：限流 / 超时 / 网络 / 5xx / 上游过载 ⇒ **会自愈**
		// ★ （211 生产库只读实测：1,418 行闸里约 80% 属这一族）。
		{CauseClassNodeProbeTransient, "node_probe 瞬时闸（限流/超时/网络/5xx，可自愈）", "等该节点探针的退避到期（重试有效）",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条被 node_probe 闸滤掉（**瞬时**失败：限流/超时/网络/5xx ⇒ **会自行恢复 ⇒ 重试有效**）⇒ 处置：等探针退避到期后重试", offers, n)
			}},
		// ★ 永久子族：密钥吊销(401/403) / 模型下线(404/410) / 余额耗尽(402)
		// ★ ⇒ **不会自愈** ⇒ 处置是换密钥或改配置 ⇒ 重试没用。
		{CauseClassNodeProbePermanent, "node_probe 永久闸（密钥吊销/模型下线/余额耗尽）", "更换该凭据的密钥或修正该模型的登记（重试无用）",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条被 node_probe 闸滤掉（**永久**失败：密钥被吊销/模型被下线/余额耗尽 ⇒ **不会自行恢复 ⇒ 重试无效**）⇒ 处置：更换密钥或修正模型登记", offers, n)
			}},
		// ★ 2026-12-09（L424 轮）补的第 14 道闸：「冷却已到期却仍未恢复」。
		//
		// ★ 为什么必须单独一道：搁浅绑定（冷却到点、探针没把它翻回来）**不是**
		// ★ 「瞬时冷却」（那会告诉客户端「等几分钟就好、重试有效」），
		// ★ 也**不是**普通的人工/配额欠债（那是「本来就不可用」）。
		// ★ 它是**第三种东西**：本来健康 ⇒ 被上游临时摘掉 ⇒ 冷却到点 ⇒ **没人翻回来**。
		// ★ 不单独分类 ⇒ 它要么被误报成「瞬时冷却」（客户端被错误引导去重试）
		// ★ 要么被误报成「结构性欠债」（运维去充值/改配置、查错方向）。
		{CauseClassExpiredUnrecovered, "冷却已到期仍未恢复（搁浅绑定）", "触发该绑定的恢复探针／人工复位该绑定",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条绑定的冷却**已到期却仍未恢复**（搁浅：不会自行恢复 ⇒ 重试无效）⇒ 处置：触发该绑定的恢复探针或人工复位该绑定", offers, n)
			}},
		// ★ 2026-12-09（L426 轮）补的第 15 道闸：凭据级**瞬时冷却**。
		//
		// ★ 与「凭据级不可用」那道闸严格相反：cooling / rate_limited /
		// ★ unreachable 是**网关自己会翻回 ready** 的三种状态 ⇒ 会自行恢复 ⇒
		// ★ 客户端该被告知「等冷却到期、重试有效」⇒ 处置是**等**，不是充值。
		{CauseClassCredentialCooling, "凭据级瞬时不可用（cooling / rate_limited / unreachable / 周期配额耗尽）", "等该凭据的冷却或配额窗口到期自动恢复（必要时人工 force-recover）",
			func(offers, n int) string {
				return fmt.Sprintf("模型已登记（%d offer），但 %d 条的凭据处于**瞬时不可用态**（cooling / rate_limited / unreachable，或周期配额耗尽 ⇒ 网关会自行翻回 ready ⇒ **重试有效**）⇒ 处置：等到期后重试（不必充值/改配置）", offers, n)
			}},
	}
}

// activeGates 返回命中数 > 0 的闸，保持 gates() 的优先序。
func (b EmptyCandidateBreakdown) activeGates() []rankedGate {
	counts := []int{
		b.BlockedByCredentialMissing, b.BlockedByCredentialStatus, b.BlockedByCredentialManualDisabled,
		b.BlockedByCredentialLifecycle, b.BlockedByCredentialQuota, b.BlockedByProviderDisabled,
		b.BlockedByUnavailableReason, b.BlockedByProviderTenant,
		// ★ 2026-12-09 事故轮补的 5 道闸（顺序与 gates() 尾部一一对应 ★
		// ★ 这个数组与 gates() 的对应关系由既有门 TestEmptyCandidateBreakdownScanOrderPinned
		// ★ 同族纪律盯着：加闸不同步改这里 ⇒ 计数错位 ⇒ 测试红）。
		b.BlockedByCredentialAvailabilityState, b.BlockedByCredentialHealth,
		b.BlockedByModelUnavailable, b.BlockedByBindingUnavailable,
		// ★ 2026-12-15：node_probe 闸**总数**只作计数、**不进闸序列**
		// ★ （它与两个子族闸并存会产出矛盾的客户端令牌 ⇒ 见 gates() 注释 ★）
		// ★ ⇒ 这里给**两个子族**的位置留位（与 gates() 里两道新闸对应 ★）。
		b.BlockedByNodeProbeTransient,
		b.BlockedByNodeProbePermanent,
		// ★ L424 轮补的第 14 道闸（顺序与 gates() 尾部一一对应 ★）。
		b.BlockedByExpiredUnrecovered,
		// ★ L426 轮补的第 15 道闸（顺序与 gates() 尾部一一对应 ★）。
		b.BlockedByCredentialCooling,
	}
	all := b.gates()
	out := make([]rankedGate, 0, len(all))
	for i := range all {
		if counts[i] > 0 {
			out = append(out, rankedGate{emptyCandidateGate: all[i], count: counts[i], order: i})
		}
	}
	return out
}

// rankedGate 是带命中数的闸；order 是优先序下标（打平时据此定先后）。
type rankedGate struct {
	emptyCandidateGate
	count int
	order int
}

// rankedGates 把命中的闸按「命中 offer 数降序、同数按优先序」排好。
//
// ★ 为什么要按命中数排（2026-11-22 211 事故）：一条 offer 可被**多道闸同时**
// 挡住，各闸计数是重叠的。旧实现按固定顺序报「第一道有命中的闸」——
// claude-sonnet-5-5 的 11 条 offer 里只有 1 条沾到 credentials.manual_disabled，
// 却被它抢了头条（「解除人工停用标记」），而真正挡住 8 条的「凭据配额态
// （上游 INSUFFICIENT_BALANCE）」被埋没 ⇒ 运维照着日志去解一个不相干的
// 标记，模型照样 503。按命中数排，头条才是「处理它能恢复最多 offer」的那道闸。
func (b EmptyCandidateBreakdown) rankedGates() []rankedGate {
	active := b.activeGates()
	sort.SliceStable(active, func(i, j int) bool { return active[i].count > active[j].count })
	return active
}

// Summarize 把归因压成一句人能直接照做的结论。
//
// ★ 只有一道闸命中 ⇒ 沿用单闸整句（逐字不变）。
// ★ 多道闸同时命中 ⇒ 列出全部闸（按命中数降序）并标明主因与处置方向——
// 只报其中一道会让运维漏掉其余的闸，按固定顺序报则会被小计数闸抢头条。
// ★ 全零 ⇒ 说明模型登记了但闸全开 ⇒ 那就是别的问题（如租户/档位/模态不匹配），
// 这句话会明说「状态不是原因」，免得运营继续朝状态方向查。
func (b EmptyCandidateBreakdown) Summarize() string {
	if b.OffersTotal == 0 {
		return "模型未登记（offers_total=0）⇒ 处置：登记模型 / 核对模型名"
	}
	ranked := b.rankedGates()
	// ★ 瞬时冷却**优先报**（2026-12-09 事故轮）：它是本次空的直接原因 ——
	// ★ 那些 offer 本来健康，是上游 503 触发的绑定级冷却把它们临时摘掉了。
	// ★ 其它闸挡住的是「本来就不可用」的 offer ⇒ 那是并存的结构性欠债，
	// ★ 混在主因里会让运维去充值/改配置，而真正该做的是「等冷却结束」。
	if b.BlockedByTransientCooldownOnly > 0 {
		head := fmt.Sprintf("模型已登记（%d offer），其中 %d 条**本来健康**的 offer 只被「瞬时冷却」挡住（可自愈 ⇒ 重试有效，最晚 %s 恢复）⇒ 本次空的直接原因=瞬时冷却",
			b.OffersTotal, b.BlockedByTransientCooldownOnly, b.transientRecoverAtText())
		if len(ranked) == 0 {
			return head
		}
		parts := make([]string, 0, len(ranked))
		for _, g := range ranked {
			parts = append(parts, fmt.Sprintf("%s %d 条", g.label, g.count))
		}
		return fmt.Sprintf("%s；并存的结构性欠债（与本次突发中断无直接因果）：%s ⇒ 处置：%s",
			head, strings.Join(parts, " > "), ranked[0].action)
	}
	switch len(ranked) {
	case 0:
		return fmt.Sprintf("模型已登记（%d offer）且状态闸全开 ⇒ 状态不是原因 ⇒ 继续查租户/档位/模态/客户端档匹配", b.OffersTotal)
	case 1:
		return ranked[0].single(b.OffersTotal, ranked[0].count)
	}
	parts := make([]string, 0, len(ranked))
	for _, g := range ranked {
		parts = append(parts, fmt.Sprintf("%s %d 条", g.label, g.count))
	}
	return fmt.Sprintf("模型已登记（%d offer），但候选被 %d 道状态闸滤空（一条 offer 可被多道闸同时挡住，计数有重叠）；按命中 offer 数：%s ⇒ 主因=%s ⇒ 处置：%s",
		b.OffersTotal, len(ranked), strings.Join(parts, " > "), ranked[0].label, ranked[0].action)
}

// transientRecoverAtText 是瞬时冷却恢复时刻的人读文本（本地时区）。
func (b EmptyCandidateBreakdown) transientRecoverAtText() string {
	t := b.TransientCooldownRecoverAt()
	if t.IsZero() {
		return "若干分钟后"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

// CauseClass 是归因的**有界分类**（R-76-3 批判审计补，2026-11-17）。
//
// # 为什么要有它
//
// db_empty 的日志冷却闸需要「归因变了就立刻放行」。但**不能**把
// `Summarize()` 的原文塞进键：Summarize() 把 offer **计数**也拼进句子
// （「模型已登记（3 offer），但 2 条…」），计数抖动（3↔4）会让键交替出现
// ⇒ 每条都是「该键首次」⇒ **洪水反而压不住**。
//
// ⇒ 所以键里放的是**有限枚举**：与 Summarize() 的分支一一对应，
// 取值集合固定 ⇒ 键空间有界（类数 × 模型数 × 租户数）。
//
// ★ 与 Summarize() 的分支顺序**必须一致**：Summarize 先说「模型压根没登记」
// （那是根因），再说状态闸。分类若与摘要顺序不同，运营会看到
// 「摘要说配额、分类说未登记」这种自相矛盾的两套结论。
const (
	// CauseClassNotRegistered：模型压根没登记（offers_total=0）。
	CauseClassNotRegistered = "not_registered"
	// CauseClassCredentialMissing：offer 挂在已删除/缺失的凭据上。
	CauseClassCredentialMissing = "cred_missing"
	// CauseClassCredentialStatus：被 credentials.status 闸滤掉。
	CauseClassCredentialStatus = "cred_status"
	// CauseClassCredentialManualDisabled：被 credentials.manual_disabled 闸滤掉。
	CauseClassCredentialManualDisabled = "cred_manual_disabled"
	// CauseClassCredentialLifecycle：被 credentials.lifecycle_status 闸滤掉。
	CauseClassCredentialLifecycle = "cred_lifecycle"
	// CauseClassCredentialQuota：被凭据配额态滤掉。
	CauseClassCredentialQuota = "cred_quota"
	// CauseClassProviderDisabled：供应商被停用。
	CauseClassProviderDisabled = "provider_disabled"
	// CauseClassUnavailableReason：被 model_offers.unavailable_reason(manual*) 滤掉。
	CauseClassUnavailableReason = "unavailable_reason"
	// CauseClassProviderTenant：offer 属于其他租户的供应商。
	CauseClassProviderTenant = "provider_tenant"
	// ★★★ 以下 5 个类是 2026-12-09 事故轮补的闸（此前**未分类、未计数**）★★★
	//
	// CauseClassCredentialAvailabilityState：被 credentials.availability_state 滤掉。
	CauseClassCredentialAvailabilityState = "cred_availability_state"
	// CauseClassCredentialHealth：被 credentials.health_status 滤掉。
	CauseClassCredentialHealth = "cred_health"
	// CauseClassModelUnavailable：被 provider_models.available 滤掉。
	CauseClassModelUnavailable = "model_unavailable"
	// CauseClassBindingUnavailable：被 (凭据,模型) 绑定级不可用滤掉（非瞬时冷却）。
	CauseClassBindingUnavailable = "binding_unavailable"
	// CauseClassNodeProbeFailed：被 node_probe 闸滤掉（**总数**：瞬时 + 永久）。
	//
	// ★ 2026-12-15：总数闸保留，但它的**处置方向随子族而变** ⇒
	// ★ 客户端令牌由**子族**决定（见 CauseClassNodeProbeTransient）。
	CauseClassNodeProbeFailed = "node_probe_failed"
	// CauseClassNodeProbeTransient：被 node_probe 闸的**瞬时子族**滤掉。
	//
	// ★ 2026-12-15 新增：限流 / 超时 / 网络 / 5xx / 上游过载 ⇒ **会自愈**
	// ⇒ 客户端令牌落 `upstream_temporarily_unavailable`（503 + Retry-After +
	// retryable=true）⇒ **重试有效**。
	//
	// ★ 为什么不是继续用「总数闸」那个分类：那个分类的处置是「等节点探针恢复
	// ★ 或人工复位」⇒ 对 80% 的瞬时失败来说那是**过度引导**（它明明自己会好）。
	CauseClassNodeProbeTransient = "node_probe_transient"
	// CauseClassNodeProbePermanent：被 node_probe 闸的**永久子族**滤掉。
	//
	// ★ 2026-12-15 新增：密钥吊销(401/403) / 模型下线(404/410) / 余额耗尽(402)
	// ⇒ **不会自愈** ⇒ 处置是换密钥或改配置 ⇒ 客户端令牌落既有
	// ⇒ `provider_disabled` 桶（**重试没用**）。
	CauseClassNodeProbePermanent = "node_probe_permanent"
	// CauseClassGatesOpen：模型已登记且状态闸全开 ⇒ 状态不是原因。
	CauseClassGatesOpen = "gates_open"
	// CauseClassDiagError：归因查询本身失败（拿不到 breakdown）。
	CauseClassDiagError = "diag_error"
	// CauseClassBindingCooldown：**本来健康、只被瞬时冷却挡住**的 offer 挡住了路由。
	//
	// ★ 为什么它是**独立的类**而不是普通闸（2026-12-09 事故轮）：
	// ★ ① 它与其它闸**性质相反** —— 其它闸挡的是「本来就不可用」的 offer
	// ★    （配额耗尽、人工停用、租户不符…）⇒ 那些是**结构性欠债**，
	// ★    它们不解释一次**突发**中断；瞬时冷却挡的是「**本来健康**、这次被
	// ★    上游 503 临时摘掉」的 offer ⇒ 它**就是**这次中断的直接原因。
	// ★ ② 处置方向相反 —— 其它闸要人去充值/启用/修配置；瞬时冷却**等几分钟就好**，
	// ★    对客户端而言「重试是有效的」。
	// ★ ⇒ 归因若把它算进别的闸（或干脆不算），客户端就会收到
	// ★ 「配额耗尽，重试无用」这种**事实错误**的文案（2026-12-09 实测即如此）。
	CauseClassBindingCooldown = "binding_cooldown"
	// CauseClassExpiredUnrecovered：**冷却已到期却仍未恢复**（搁浅绑定）的 offer 挡住了路由。
	//
	// ★ 2026-12-09（L424 轮）补：搁浅绑定是**第三种**东西 ——
	// ★   · 不是「瞬时冷却」（那类**会**自行恢复 ⇒ 客户端该被告知「重试有效」）
	// ★   · 也不是「结构性欠债」（那类**本来就**不可用 ⇒ 要人去充值/改配置）
	// ★ 它是「本来健康 ⇒ 被上游临时摘掉 ⇒ 冷却到点 ⇒ **没人翻回来**」。
	// ★ 不单列 ⇒ 要么被误报成瞬时冷却（**客户端被错误引导去重试**）、
	// ★ 要么被误报成结构性欠债（**运维查错方向**）。
	CauseClassExpiredUnrecovered = "expired_unrecovered"
	// CauseClassCredentialCooling：**凭据级瞬时不可用**（availability_state ∈
	// cooling / rate_limited / unreachable，或 quota_state = periodic_exhausted）
	// 挡住了路由。
	//
	// ★ 2026-12-20（211 取证轮）：周期配额耗尽并入本类 —— 同样「到点自愈」。
	// ★ 修前它落 CauseClassCredentialAvailabilityState（suspended）⇒ 客户端被告知
	// ★ 「重试没用」，而它带着明确的 availability_recover_at。
	//
	// ★ 2026-12-09（L426 轮）补：这三种状态是**网关自己会翻回 ready** 的三种
	// ⇒ 会自行恢复 ⇒ 客户端令牌与绑定级瞬时冷却**同一个**
	// （upstream_temporarily_unavailable）⇒ 503 ＋ Retry-After ＋ 可重试。
	// ★ 而 suspended（配额永久/余额耗尽/吊销）与 auth_failed（鉴权失败）
	// 不在其中 ⇒ 它们维持「要人处理」的既有语义（provider_disabled）。
	CauseClassCredentialCooling = "cred_cooling"
)

// CauseClass 返回归因的**有界分类**。
//
// 与 Summarize() 的主因严格一致：多闸命中时取「命中数最多」的那道闸
// （打平按既有优先序），单闸 / 零闸与旧版相同。
func (b EmptyCandidateBreakdown) CauseClass() string {
	if b.OffersTotal == 0 {
		return CauseClassNotRegistered
	}
	// ★ 瞬时冷却优先（2026-12-09 事故轮）：它是本次空的**直接原因**
	// ★ （那些 offer 本来健康）⇒ 与 Summarize 的头条保持一致。
	if b.BlockedByTransientCooldownOnly > 0 {
		return CauseClassBindingCooldown
	}
	ranked := b.rankedGates()
	if len(ranked) == 0 {
		return CauseClassGatesOpen
	}
	return ranked[0].class
}

// emptyCandidateBreakdownSQL 是归因查询。
//
// ★★ 闸的集合**逐条对齐** provider/client.go 的候选 SQL（loadCandidatesByModalityDB）：
// ★   · credentials.status
// ★   · credentials.lifecycle_status
// ★   · credentials.manual_disabled（2026-11-12 批判审计 P2 补数：此前 CTE
// ★     算了没用 ⇒ 该闸触发时报「状态不是原因」假归因）
// ★   · credentials.quota_state
// ★   · providers.enabled / providers.manual_disabled / base_url / protocol
// ★   · model_offers.unavailable_reason LIKE 'manual%'
// ★ ★★ 「模型匹配」这一段也用**同一套 4 路矩阵**（canonical_raw_name / standardized_name /
// ★ ★★ models_canonical.canonical_name / model_aliases）—— ★★ 否则会出现
// ★ ★★ 「诊断说模型没登记、实际模型登记在别名上」的假归因。
//
// ★ ★★ 租户闸（2026-12-05 L350 轮补）：「其他租户」这道闸**必须用候选 SQL 的同一条**
// ★ ★★ 可用性判定取反（共享件 candidateDiagTenantUsableSQL）—— ★★ 候选 SQL 的租户过滤是
// ★ ★★   (p.tenant_id = $2 OR p.tenant_id = 'default')
// ★ ★★ 即「请求租户**或共享的 'default' 租户**」都算可用 ⇒ ★★ 'default' 租户的供应商
// ★ ★★ 对任何请求都可见 ⇒ ★★ 它**不是**「其他租户」⇒ ★★ 旧写法
// ★ ★★ `p_tenant_id IS DISTINCT FROM $2`（① 未回落空租户 ② 未认 'default' 共享租户）
// ★ ★★ 会把**全部** offer 算成「其他租户」⇒ ★★ 命中数最大 ⇒ ★★ 排到主因 ⇒
// ★ ★★ 客户端收到 403 permission_error +「属于另一个租户」—— ★★ 而这是虚构的
// ★ ★★ （S06 实测复现：被指的供应商就在 'default' 租户里）。
// ★ ★★ ★ PostgreSQL 解析坑（2026-12-05 实测）：COALESCE 的第一个实参若**带顶层 OR**，
// ★ ★★ 且没有**再包一层括号**，解析器会在逗号处报
// ★ ★★ `syntax error at or near ","`（LOCATION: scanner_yyerror）—— ★★ 词法器级错误，
// ★ ★★ 不是语法结构错 ⇒ ★★ 故下面写成 COALESCE( (可用性判定), FALSE )：**双层括号**。
// emptyCandidateBreakdownSQL 是归因查询。
//
// ★★ 口径必须与 provider/client.go 的候选 SQL 逐条对齐 ★★
//
// ★ 2026-12-09 事故轮（211 真机 claude-sonnet-5-5 大量请求失败）**实测出 5 道漏统计的闸**：
// ★ 旧口径只数 8 道闸 ⇒ 4 条**本来健康**的 offer 被「绑定级瞬时冷却」挡住这件事，
// ★ 旧口径一条都没数到 ⇒ 归因报「凭据配额态 6 条 ⇒ 处置：充值/解封」，
// ★ 而真相是「上游 503 触发的 5 分钟可自愈冷却」⇒ **归因把运维引向了错误的动作**。
// ★ 补齐后同一场景报「4 条本来健康的 offer 被瞬时冷却挡住（重试有效）」。
//
// ★ 闸的集合逐条对齐 v_routable_credential_models.is_routable（迁移 417）：
// ★   · credentials.status / lifecycle_status / manual_disabled
// ★   · credentials.availability_state = 'ready'      ★★ 2026-12-09 补
// ★   · credentials.quota_state NOT IN (permanently_exhausted, balance_exhausted,
// ★     periodic_exhausted)                                  ★★ 2026-12-20 订正：视图自迁移
// ★     460 起拦三个值；这里按**处置方向**拆成两道闸 —— 硬配额两个值进
// ★     g_cred_quota（充值/解封），周期配额进 g_cred_cooling（到点自愈）。
// ★   · credentials.health_status IN (healthy, unknown) ★★ 2026-12-09 补
// ★   · providers.enabled / manual_disabled / base_url / protocol
// ★   · provider_models.available = TRUE                ★★ 2026-12-09 补
// ★   · credential_model_bindings.available = TRUE      ★★ 2026-12-09 补
// ★   · node_probe_state 的 last_direct_ok/next_retry_at 闸 ★★ 2026-12-09 补
// ★   · model_offers.unavailable_reason LIKE 'manual%%'
//
// ★ ★★ 「模型匹配」这一段用**同一套 4 路矩阵**（canonical_raw_name / standardized_name /
// ★ ★★ models_canonical.canonical_name / model_aliases）—— ★★ 否则会出现
// ★ ★★ 「诊断说模型没登记、实际模型登记在别名上」的假归因。
//
// ★ ★★ 租户闸用候选 SQL 的同一条可用性判定（共享件 candidateDiagTenantUsableSQL）。
//
// ★ ★★ 连接键（2026-12-09 实测确认）：`model_offers` **本身就是**视图
// ★ ★★ （credential_model_bindings × provider_models）⇒ `mo.id` **就是** `cmb.id`
// ★ ★★ ⇒ 绑定级闸（cmb.available / cmb.unavailable_reason / cmb.unavailable_recover_at）
// ★ ★★ 可以直接取到，不需要再猜「哪个绑定属于这个 offer」。
// ★ 2026-12-15：它从 `const` 变成 `var` —— 因为 SQL 里嵌了**运行期**渲染的
// 瞬时错误码名单（internal/probeerrclass.SQLTransientCodesLiteral()）
// ⇒ 常量无法承载函数调用 ⇒ **名单仍只有一份**（在 probeerrclass 里），
// ⇒ 这里只是把那份名单**渲染**进 SQL 文本。
var emptyCandidateBreakdownSQL = `
WITH matched AS (
    SELECT mo.id AS offer_id,
           mo.credential_id,
           c.id IS NULL                                       AS credential_missing,
           COALESCE(c.status, 'active')                       AS c_status,
           COALESCE(c.lifecycle_status, 'active')             AS c_lifecycle,
           COALESCE(c.quota_state, 'ok')                      AS c_quota,
           COALESCE(c.manual_disabled, FALSE)                 AS c_manual_disabled,
           COALESCE(c.health_status, 'unknown')               AS c_health,
           COALESCE(c.availability_state, 'ready')            AS c_avail_state,
           c.availability_recover_at                          AS c_recover_at,
           COALESCE(p.enabled, FALSE)                         AS p_enabled,
           COALESCE(p.manual_disabled, FALSE)                 AS p_manual_disabled,
           COALESCE(p.base_url, '')                           AS p_base_url,
           COALESCE(p.protocol, '')                           AS p_protocol,
           p.tenant_id                                        AS p_tenant_id,
           COALESCE(pm.available, TRUE)                       AS pm_available,
           COALESCE(cmb.available, TRUE)                      AS cmb_available,
           COALESCE(cmb.unavailable_reason, '')               AS cmb_reason,
           cmb.unavailable_recover_at                         AS cmb_recover_at,
           COALESCE(nps.last_direct_ok, TRUE)                 AS nps_direct_ok,
           nps.next_retry_at                                  AS nps_next_retry_at,
           -- ★ 2026-12-15：node_probe 闸的**瞬时/永久分族**要读错误码 ⇒
           -- ★ 必须把 last_err_code 带出来（此前诊断只读 ok 位与重试时刻）。
           COALESCE(nps.last_err_code, '')                     AS nps_err_code
    FROM model_offers mo
    LEFT JOIN credentials c ON c.id = mo.credential_id
    LEFT JOIN providers  p ON p.id = c.provider_id
    LEFT JOIN models_canonical mc ON mc.id = mo.canonical_id
    LEFT JOIN credential_model_bindings cmb ON cmb.id = mo.id
    LEFT JOIN provider_models pm ON pm.id = cmb.provider_model_id
    LEFT JOIN node_probe_state nps
           ON nps.credential_id = mo.credential_id
          AND nps.raw_model_name = mo.raw_model_name
    WHERE (
        mo.canonical_raw_name = $1
        OR mo.standardized_name = $1
        OR mc.canonical_name = $1
        OR EXISTS (
            SELECT 1 FROM model_aliases ma
            WHERE ma.raw_name = $1
              AND COALESCE(ma.status, 'active') = 'active'
              AND (mo.canonical_id IS NOT NULL AND ma.canonical_id = mo.canonical_id)
        )
    )
),
flags AS (
    SELECT m.*,
           (NOT credential_missing AND c_status <> 'active')   AS g_cred_status,
           (NOT credential_missing AND c_manual_disabled)      AS g_cred_manual_disabled,
           (NOT credential_missing AND c_lifecycle <> 'active') AS g_cred_lifecycle,
           -- ★ 硬配额（要充值 / 解封 ⇒ 重试没用）。周期配额（periodic_exhausted）
           -- ★ 不在这里：它到点自愈 ⇒ 见 g_cred_cooling（2026-12-20）。
           (NOT credential_missing AND c_quota IN ('permanently_exhausted', 'balance_exhausted')) AS g_cred_quota,
           (NOT credential_missing AND (NOT p_enabled OR p_manual_disabled OR p_base_url = '' OR p_protocol = '')) AS g_provider_disabled,
           (NOT credential_missing AND NOT COALESCE(` + candidateDiagTenantUsableSQL + `, FALSE)) AS g_provider_tenant,
           (NOT credential_missing AND cmb_reason LIKE 'manual%%') AS g_unavailable_reason,
           (NOT credential_missing AND NOT pm_available)        AS g_model_unavailable,
           -- ★ 2026-12-20：周期配额耗尽写的 suspended 与配额态是**同一件事** ⇒
           -- ★ 不在这里重复计数（否则客户端同时拿到「会自愈」与「重试没用」两个
           -- ★ 矛盾令牌）⇒ 归 g_cred_cooling。
           (NOT credential_missing AND c_avail_state <> 'ready'
            AND c_avail_state NOT IN ('cooling', 'rate_limited', 'unreachable')
            AND c_quota IS DISTINCT FROM 'periodic_exhausted') AS g_cred_avail_state,
           -- ★★★ L426 轮补：凭据级**瞬时冷却**单列一道闸 ★★★
           --
           -- ★ 为什么必须单列（**211 真机实测**）：凭据 99023 在上游限流风暴里
           -- ★ 处于 availability_state='rate_limited'（或 'unreachable'）、
           -- ★ 且**带着未来的** availability_recover_at（分钟级）⇒ 网关自己
           -- ★ 会把它翻回 ready ⇒ 客户端该被告知「**会自行恢复、重试有效**」。
           -- ★ 而旧口径把它并进 g_cred_avail_state ⇒ 客户端令牌
           -- ★ provider_disabled ⇒ 文案「重试没用」⇒ **事实错误**。
           --
           -- ★ 这三种状态是「网关自己会翻回 ready」的那三种：
           -- ★   · domains/credential/writer.go 的可用位复位路径（成功即回 ready）
           -- ★   · bg/credential_recovery.go 的恢复 tick（到点即回 ready）
           -- ★ 而 suspended（配额永久/余额耗尽/吊销）与 auth_failed（鉴权失败）
           -- ★ 不在其中 ⇒ 它们维持「要人处理」的既有语义。
           -- ★ 2026-12-20（211 取证轮）：周期配额耗尽（quota_state='periodic_exhausted'）
           -- ★ 归入同一族 —— 它同样带 availability_recover_at，到点由恢复 tick
           -- ★ （bg/credential_recovery.go 的 availability_recover / quota_periodic_recover）
           -- ★ 翻回 ⇒ 会自行恢复。修前它既不进 g_cred_quota（只认硬配额）⇒ 落
           -- ★ g_cred_avail_state（suspended）⇒ 客户端令牌 provider_disabled
           -- ★ 「重试没用」⇒ **事实错误**（211 实证：凭据 34 / 35 / 62 周期耗尽期间）。
           (NOT credential_missing AND (c_avail_state IN ('cooling', 'rate_limited', 'unreachable')
                                       OR c_quota = 'periodic_exhausted')) AS g_cred_cooling,
           -- ★ 瞬时凭据态下的 health_status='unreachable' 是**同一件事**
           -- （不是第二条独立欠债）⇒ 不重复计数 ⇒ 否则客户端会同时收到
           -- 「暂时不可用」＋「已被运维停用」两个**互相矛盾**的令牌。
           (NOT credential_missing AND c_health NOT IN ('healthy', 'unknown')
            AND c_avail_state NOT IN ('cooling', 'rate_limited', 'unreachable')) AS g_cred_health,
           -- ★★★ 绑定级不可用的**三桶**口径（L424 轮）★★★
           --
           -- ★ 可重试族 R（下面三处名单必须**逐字一致**）：
           -- ★   writer 写的瞬时类（并发/限流/首字节超时/无可用通道）
           -- ★   ＋ 凭据级瞬时（auto_credential_rate_limit / auto_credential_transient）
           -- ★   ＋ 探针写的瞬时类（**按探针自己的 kind 分类**表达 ★）：
           -- ★     timeout / stream_timeout / network_error / network / dns_error /
           -- ★     connection_error / http_000 / http_429 / rate_limit /
           -- ★     upstream_down / empty_response ＋ **任意 5xx**（probe_http_5%）
           -- ★   ⇒ 名单**不再手列 5xx** ⇒ 上游返 504/520/521/524 时不再漏族
           -- ★     （L425 轮实测词表：node_probe_state.last_err_code 里
           -- ★      timeout 2 条 / upstream_down 2 条 / network 1 条**不在**旧名单）
           -- ★ 桶①「**仍在冷却**」⇒ g_transient_only（会自行恢复 ⇒ 重试有效）
           -- ★ 桶②「**冷却已到期却仍未恢复**」（搁浅）⇒ g_expired_unrecovered
           -- ★ 桶③「**永久证据族**」（人工下线 / 探测判死 / 配额永久 / 410·404 等）⇒ g_binding_unavailable
           -- ★ ⇒ 三桶**互斥**，每条冻结行必落其一 ⇒ 归因不再有「看不见的行」。
           (NOT credential_missing AND NOT cmb_available
            AND NOT (cmb_reason IN ('auto_concurrent', 'auto_rate_limit', 'auto_stream_timeout', 'auto_no_available_channel',
                                    'auto_credential_rate_limit', 'auto_credential_transient',
                                    'probe_http_429', 'probe_rate_limit',
                                    'probe_timeout', 'probe_stream_timeout',
                                    'probe_network_error', 'probe_network', 'probe_dns_error',
                                    'probe_connection_error', 'probe_http_000',
                                    'probe_upstream_down', 'probe_empty_response')
                     OR cmb_reason LIKE 'probe_http_5%')) AS g_binding_unavailable,
           (NOT credential_missing AND NOT nps_direct_ok AND nps_next_retry_at > now()) AS g_node_probe_failed,
           -- ★★★ 2026-12-15：node_probe 闸的**瞬时 / 永久分族** ★★★
           --
           -- ★ 为什么必须分（★ 211 生产库只读实测 ★）：
           -- ★   当前生效的 node_probe 闸 1,418 行里，**瞬时族**（429/timeout/
           -- ★   network/5xx）约 1,140 行（**80%**）⇒ 它们**会自愈**
           -- ★   （限流会退、负载会降、网络会恢复）⇒ 客户端该被告知
           -- ★   「等一下就好、重试有效」。
           -- ★   而旧口径把**整个**闸判成「重试没用」⇒ 那 80% 被说成
           -- ★   「永远不会好」⇒ **事实错误** ⇒ 客户端放弃一个会恢复的东西。
           --
           -- ★ 名单的**单一事实源**＝ internal/probeerrclass ⇒ 这里由它渲染
           -- ★ ⇒ **不手写第二份名单**（L425 轮「手列名单总会漏族」的病根）。
           -- ★ ★ 5xx 走**前缀臂**（LIKE 'http_5%'）⇒ 覆盖 500/502/503/504/520…
           (NOT credential_missing AND NOT nps_direct_ok AND nps_next_retry_at > now()
            AND (lower(nps_err_code) IN (` + probeerrclass.SQLTransientCodesLiteral() + `)
                 OR lower(nps_err_code) LIKE 'http_5%')) AS g_node_probe_transient,
           (NOT credential_missing AND NOT nps_direct_ok AND nps_next_retry_at > now()
            AND NOT (lower(nps_err_code) IN (` + probeerrclass.SQLTransientCodesLiteral() + `)
                     OR lower(nps_err_code) LIKE 'http_5%')) AS g_node_probe_permanent,
           -- ★★★ 本次空的**直接原因**：本来健康、只被瞬时冷却挡住（可自愈 ⇒ 重试有效）
           (NOT credential_missing
            AND c_status = 'active'
            AND NOT c_manual_disabled
            AND c_lifecycle = 'active'
            AND c_avail_state = 'ready'
            AND c_health IN ('healthy', 'unknown')
            AND p_enabled
            AND NOT p_manual_disabled
            AND p_base_url <> ''
            AND p_protocol <> ''
            AND COALESCE(` + candidateDiagTenantUsableSQL + `, FALSE)
            AND pm_available
            AND cmb_reason IS DISTINCT FROM 'manual'
            AND NOT (NOT nps_direct_ok AND nps_next_retry_at > now())
            -- ★ 2026-12-20：「其它闸全开」必须含配额闸（视图口径的三个值）——
            -- ★ ready + 配额耗尽的 offer 不是「本来健康」。
            AND c_quota NOT IN ('permanently_exhausted', 'balance_exhausted', 'periodic_exhausted')
            AND NOT cmb_available
            -- ★ 可重试族 R（与 g_binding_unavailable 的 NOT IN 名单**逐字一致** ★）。
            AND (cmb_reason IN ('auto_concurrent', 'auto_rate_limit', 'auto_stream_timeout', 'auto_no_available_channel',
                                'auto_credential_rate_limit', 'auto_credential_transient',
                                'probe_http_429', 'probe_rate_limit',
                                'probe_timeout', 'probe_stream_timeout',
                                'probe_network_error', 'probe_network', 'probe_dns_error',
                                'probe_connection_error', 'probe_http_000',
                                'probe_upstream_down', 'probe_empty_response')
                 OR cmb_reason LIKE 'probe_http_5%')
            -- ★ L424 轮补：冷却**已到期**的行**不是**「瞬时冷却」——它不会自行恢复
            -- （到点只是「允许再探针」，探针成功才会翻回来）⇒ 客户端不该被告知
            -- 「等几分钟就好、重试有效」⇒ 那类行改归「已到期未恢复」闸。
            AND (cmb_recover_at IS NULL OR cmb_recover_at > now())
           ) AS g_transient_only,
           -- ★ L424 轮补的第 14 道闸：冷却**已到期却仍未恢复**（搁浅绑定）。
           (NOT credential_missing AND NOT cmb_available
            AND (cmb_reason IN ('auto_concurrent', 'auto_rate_limit', 'auto_stream_timeout', 'auto_no_available_channel',
                                'auto_credential_rate_limit', 'auto_credential_transient',
                                'probe_http_429', 'probe_rate_limit',
                                'probe_timeout', 'probe_stream_timeout',
                                'probe_network_error', 'probe_network', 'probe_dns_error',
                                'probe_connection_error', 'probe_http_000',
                                'probe_upstream_down', 'probe_empty_response')
                 OR cmb_reason LIKE 'probe_http_5%')
            AND cmb_recover_at IS NOT NULL AND cmb_recover_at <= now()) AS g_expired_unrecovered
    FROM matched m
)
SELECT
    COUNT(*)::int AS offers_total,
    COUNT(*) FILTER (WHERE credential_missing)::int AS blocked_by_credential_missing,
    COUNT(*) FILTER (WHERE g_cred_status)::int AS blocked_by_credential_status,
    COUNT(*) FILTER (WHERE g_cred_manual_disabled)::int AS blocked_by_credential_manual_disabled,
    COUNT(*) FILTER (WHERE g_cred_lifecycle)::int AS blocked_by_credential_lifecycle,
    COUNT(*) FILTER (WHERE g_cred_quota)::int AS blocked_by_credential_quota,
    COUNT(*) FILTER (WHERE g_provider_disabled)::int AS blocked_by_provider_disabled,
    COUNT(*) FILTER (WHERE g_provider_tenant)::int AS blocked_by_provider_tenant,
    COUNT(*) FILTER (WHERE g_unavailable_reason)::int AS blocked_by_unavailable_reason,
    COUNT(*) FILTER (WHERE g_cred_avail_state)::int AS blocked_by_credential_availability_state,
    COUNT(*) FILTER (WHERE g_cred_health)::int AS blocked_by_credential_health,
    COUNT(*) FILTER (WHERE g_model_unavailable)::int AS blocked_by_model_unavailable,
    COUNT(*) FILTER (WHERE g_binding_unavailable)::int AS blocked_by_binding_unavailable,
    COUNT(*) FILTER (WHERE g_node_probe_failed)::int AS blocked_by_node_probe_failed,
    COUNT(*) FILTER (WHERE g_transient_only)::int AS blocked_by_transient_cooldown_only,
    -- ★ 恢复时刻 ＝ 绑定级冷却的最晚恢复 ∧ **凭据级冷却**自己计划恢复的时刻。
    -- ★ 凭据那一侧只在 availability_recover_at **仍在未来**时才算数
    -- ★ （已过期就不给值 ⇒ 客户端拿不到 Retry-After ⇒ **宁可不给，也不给错值** ★）。
    COALESCE(floor(EXTRACT(EPOCH FROM GREATEST(
        COALESCE(MAX(cmb_recover_at) FILTER (WHERE g_transient_only), to_timestamp(0)),
        COALESCE(MAX(c_recover_at) FILTER (WHERE g_cred_cooling AND c_recover_at > now()), to_timestamp(0))
    )))::bigint, 0) AS transient_cooldown_recover_at_unix,
    -- ★ L424 轮补的第 14 道闸计数（追加在最后一列 ⇒ 扫描顺序门同步盯住 ★）。
    COUNT(*) FILTER (WHERE g_expired_unrecovered)::int AS blocked_by_expired_unrecovered,
    -- ★ L426 轮补：凭据级瞬时冷却计数（追加在最后一列 ⇒ 扫描顺序门同步盯住 ★）。
    COUNT(*) FILTER (WHERE g_cred_cooling)::int AS blocked_by_credential_cooling,
    -- ★★★ 2026-12-15：node_probe 闸的**瞬时 / 永久**分族计数 ★★★
    -- ★ （追加在最后两列 ⇒ 扫描顺序门同步盯住 ★）
    -- ★ ★ 注意：这两列之和 ＝ blocked_by_node_probe_failed（那个总数**逐字未变** ★）
    COUNT(*) FILTER (WHERE g_node_probe_transient)::int AS blocked_by_node_probe_transient,
    COUNT(*) FILTER (WHERE g_node_probe_permanent)::int AS blocked_by_node_probe_permanent,
    -- ★ 2026-12-15：node_probe **瞬时**子族的**探针退避到期时刻**（epoch 秒）。
    --
    -- ★ 用途：给客户端一个**具体的** Retry-After ⇒ 「等探针退避到期后重试」
    -- ★ 而不是「等一下就好」这种没有量纲的指引。
    -- ★ ★ 只取**仍在未来**的值（已过期的退避时刻说明它已经被重新排过探针 ⇒
    -- ★ 那个值是错的 ⇒ **宁可不给，也不给错值** ★）。
    COALESCE(floor(EXTRACT(EPOCH FROM MAX(nps_next_retry_at)
        FILTER (WHERE g_node_probe_transient AND nps_next_retry_at > now())))::bigint, 0)
        AS node_probe_recover_at_unix
FROM flags`

// 客户端可见的「候选为空」原因令牌。**有界**、**不含 offer 计数**——计数是
// 运营侧信息（有多少条上游凭据），只进日志与管理面；给客户端的是「哪一类
// 原因 + 该怎么办」。
const (
	// ClientCauseQuota：候选全被凭据配额态挡住（上游额度/余额耗尽）。
	ClientCauseQuota = "upstream_quota_exhausted"
	// ClientCauseDisabled：候选全被运维开关挡住（供应商/凭据人工停用、生命周期
	// 停用、遗留 v1 status、offer 人工下线）。
	ClientCauseDisabled = "provider_disabled"
	// ClientCauseCredentialMissing：候选挂在已删除/缺失的凭据上。
	ClientCauseCredentialMissing = "credential_missing"
	// ClientCauseOtherTenant：候选的供应商属于其它租户。
	ClientCauseOtherTenant = "provider_not_in_tenant"
	// ClientCauseNotRegistered：模型未登记。
	ClientCauseNotRegistered = "model_not_registered"
	// ClientCauseUpstreamCooling：候选**本来健康**，但被上游触发的**瞬时冷却**
	// 临时挡住 ⇒ **重试是有效的**（等冷却结束即可）。
	//
	// ★ 2026-12-09 事故轮新增。此前这类空候选被报成 ClientCauseQuota
	// ★ （「上游配额/余额耗尽」）＋ 文案「Retrying the same request will not help」
	// ★ ⇒ **事实错误**：211 真机实测被挡住的是 5 分钟可自愈的绑定冷却，
	// ★ 客户端照着「重试无用」的文案放弃，而等 5 分钟就能成。
	ClientCauseUpstreamCooling = "upstream_temporarily_unavailable"
)

func clientCauseFor(class string) string {
	switch class {
	case CauseClassCredentialQuota:
		return ClientCauseQuota
	case CauseClassBindingCooldown:
		return ClientCauseUpstreamCooling
	// ★ L426 轮：凭据级瞬时冷却与绑定级瞬时冷却**同一个客户端令牌**
	// （都「会自行恢复」⇒ 503 ＋ Retry-After ＋ 重试有效）。
	case CauseClassCredentialCooling:
		return ClientCauseUpstreamCooling
	case CauseClassCredentialStatus, CauseClassCredentialManualDisabled,
		CauseClassCredentialLifecycle, CauseClassProviderDisabled, CauseClassUnavailableReason,
		CauseClassCredentialAvailabilityState, CauseClassCredentialHealth,
		CauseClassModelUnavailable, CauseClassBindingUnavailable,
		// ★ 2026-12-15：node_probe **永久**子族 ⇒ 与「重试没用」那一桶同族
		// ★ （密钥吊销 / 模型下线 / 余额耗尽 ⇒ 不会自愈）。
		CauseClassNodeProbePermanent,
		// ★ L424 轮补：搁浅绑定**不会自行恢复** ⇒ 归入「重试无用」那一桶
		// ★ （与「瞬时冷却 ⇒ 重试有效」严格相反 ★）。
		CauseClassExpiredUnrecovered:
		return ClientCauseDisabled
	// ★ 2026-12-15：node_probe **瞬时**子族 ⇒ 与绑定级/凭据级瞬时冷却
	// ★ **同一个客户端令牌**（都「会自行恢复」⇒ 503 ＋ Retry-After ＋ 可重试）。
	// ★ ★ 211 生产库只读实测：node_probe 闸 1,418 行里约 **80%** 属这一族 ⇒
	// ★ 旧口径把这 80% 说成「重试没用」是**事实错误**。
	case CauseClassNodeProbeTransient:
		return ClientCauseUpstreamCooling
	case CauseClassCredentialMissing:
		return ClientCauseCredentialMissing
	case CauseClassProviderTenant:
		return ClientCauseOtherTenant
	case CauseClassNotRegistered:
		return ClientCauseNotRegistered
	}
	return ""
}

// ClientCauses 把归因压成**客户端可见**的原因令牌：按主因优先、去重。
//
// 返回空切片表示「状态闸解释不了这次空」（闸全开 / 归因查询没跑成）⇒ 调用方
// 必须维持通用文案，不得编一个原因。
//
// ★ 为什么要给客户端（2026-11-22 211 事故）：claude-sonnet-5-5 的 7 条候选
// 全部余额耗尽时，客户端每笔拿到的都是 "No available provider for model
// 'claude-sonnet-5-5'" + overloaded_error——读起来是「过载了，等等再试」，
// 实际是上游没余额、重试一百次也一样。owner 原话：这类的错误要如实地
// 返回给客户端，不要让人迷惑。
func (b EmptyCandidateBreakdown) ClientCauses() []string {
	seen := map[string]bool{}
	out := make([]string, 0, 2)
	add := func(class string) {
		c := clientCauseFor(class)
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	if b.OffersTotal == 0 {
		add(CauseClassNotRegistered)
		return out
	}
	// ★ 瞬时冷却**排在最前**（2026-12-09 事故轮）：它是本次空的直接原因，
	// ★ 且是**唯一可重试**的那一类 ⇒ 客户端拿到的第一个原因必须能指导它重试。
	if b.BlockedByTransientCooldownOnly > 0 {
		add(CauseClassBindingCooldown)
	}
	// ★ L426 轮：凭据级瞬时冷却（cooling / rate_limited / unreachable）同样是
	// ★ 「**会自行恢复**」的一类 ⇒ 同一个客户端令牌 ⇒ 也必须排在最前 ⇒
	// ★ 否则客户端会先看到「已被运维停用」那种**反向**指引。
	if b.BlockedByCredentialCooling > 0 {
		add(CauseClassCredentialCooling)
	}
	// ★ 2026-12-15：node_probe **瞬时**子族同样是「会自行恢复」的一类 ⇒
	// ★ 同一个客户端令牌 ⇒ 也排在最前 ⇒ 否则客户端会先看到「已被运维停用」
	// ★ 那种**反向**指引（而实测 80% 的 node_probe 闸属这一族）。
	if b.BlockedByNodeProbeTransient > 0 {
		add(CauseClassNodeProbeTransient)
	}
	for _, g := range b.rankedGates() {
		add(g.class)
	}
	return out
}

// diagRowQuerier 是归因查询所需的**最小 DB 面**（*pgxpool.Pool 天然满足）。
//
// ★ 为什么把它抽出来：★ 归因的**租户参数**（★ 空租户要不要回落成 'default' ★）
// ★ 是本轮修的核心（★ 改前 ⇒ 客户端拿到虚构的 403 permission_error ★），
// ★ 而回落发生在**调用查询之前** ⇒ ★ 若只能通过 *pgxpool.Pool 触发，
// ★ 就只能用真库腿验（★ 慢、★ 且 CI 上多半 skip ★）⇒ ★ 抽成接口后，
// ★ 一个**假 querier** 就能钉住「传进 SQL 的租户参数」⇒ ★ 门有牙、★ 且确定性。
type diagRowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// diagnoseEmptyCandidatesWith 是归因查询本体（可注入 querier ⇒ 可测）。
//
// ★ ★ 这里做**空租户回落**（★ normalizeCandidateTenant ★）—— ★ 与候选 SQL
// ★ （provider/client.go 的 loadCandidatesByModalityDB）**同一份实现**。
// ★ ★ 改前这里原样传空串 ⇒ 归因 SQL 的租户闸把「请求没有租户」
// ★ 误判成「这些 offer 属于其他租户」⇒ ★ 命中数最大 ⇒ ★ 排到主因 ⇒
// ★ ★ 客户端拿到 403 permission_error +「providers belong to another tenant」
// ★ ★ —— ★★ 而被指的供应商**就在 'default' 租户里**（★ S06 实测复现 ★）。
func diagnoseEmptyCandidatesWith(ctx context.Context, q diagRowQuerier, model, tenantID string) (EmptyCandidateBreakdown, error) {
	var b EmptyCandidateBreakdown
	lookup := strings.ToLower(strings.TrimSpace(model))
	if lookup == "" {
		return b, fmt.Errorf("empty model")
	}
	// $2 = tenantID：与候选 SQL 的 p.tenant_id=$2 同参（审计 P2 补）。
	tenantID = normalizeCandidateTenant(tenantID)
	row := q.QueryRow(ctx, emptyCandidateBreakdownSQL, lookup, tenantID)
	if err := row.Scan(emptyCandidateScanTargets(&b)...); err != nil {
		return EmptyCandidateBreakdown{}, err
	}
	return b, nil
}

// diagnoseEmptyCandidates 给出「候选为空」的归因。
//
// ★ 只在**已经判空**的路径调用 ⇒ 成功路径零开销。
// ★ 查询失败**不改变**调用方的结论（诊断是旁路）⇒ 返回 zero value + err。
func (c *Client) diagnoseEmptyCandidates(ctx context.Context, model, tenantID string) (EmptyCandidateBreakdown, error) {
	var b EmptyCandidateBreakdown
	if c.dbPool == nil {
		return b, fmt.Errorf("routing DB not configured")
	}
	return diagnoseEmptyCandidatesWith(ctx, c.dbPool, model, tenantID)
}

// DiagnoseEmptyCandidates 是 diagnoseEmptyCandidates 的导出面：给协议
// handler 在「候选为空」出口做一次客户端可见的归因（见 ClientCauses）。
// 它是一次只读旁路查询——调用方必须吞掉错误并退回通用文案。
func (c *Client) DiagnoseEmptyCandidates(ctx context.Context, model, tenantID string) (EmptyCandidateBreakdown, error) {
	return c.diagnoseEmptyCandidates(ctx, model, tenantID)
}

// emptyCandidateScanTargets 返回与 emptyCandidateBreakdownSQL 终端 SELECT
// 列序**逐位同序**的 Scan 目标切片。§695 列序钉（2026-11-12）：这条平行
// 数组此前靠人眼对位（批判审计正是抓出「列了但没数」的 manual_disabled），
// 收敛到单一构造点后由 TestEmptyCandidateBreakdownScanOrderPinned 机器钉住
// ——加列不改这里 / 改这里不加列 / 调序，任一漂移当场红。
func emptyCandidateScanTargets(b *EmptyCandidateBreakdown) []any {
	return []any{
		&b.OffersTotal,
		&b.BlockedByCredentialMissing,
		&b.BlockedByCredentialStatus,
		&b.BlockedByCredentialManualDisabled,
		&b.BlockedByCredentialLifecycle,
		&b.BlockedByCredentialQuota,
		&b.BlockedByProviderDisabled,
		&b.BlockedByProviderTenant,
		&b.BlockedByUnavailableReason,
		// ★ 2026-12-09 事故轮补的 5 道闸 + 瞬时冷却计数（顺序与 SQL 终端
		// ★ SELECT 逐位同序 ★ 加列不改这里 / 改这里不加列 / 调序 ⇒ 任一漂移当场红）。
		&b.BlockedByCredentialAvailabilityState,
		&b.BlockedByCredentialHealth,
		&b.BlockedByModelUnavailable,
		&b.BlockedByBindingUnavailable,
		&b.BlockedByNodeProbeFailed,
		&b.BlockedByTransientCooldownOnly,
		&b.TransientCooldownRecoverAtUnix,
		// ★ L424 轮补的第 14 道闸（追加在最后一列 ⇒ 与 SQL 终端 SELECT 逐位同序 ★）。
		&b.BlockedByExpiredUnrecovered,
		// ★ L426 轮补的第 15 道闸（追加在最后一列 ⇒ 与 SQL 终端 SELECT 逐位同序 ★）。
		&b.BlockedByCredentialCooling,
		// ★ 2026-12-15：node_probe 闸的瞬时 / 永久分族（追加在最后两列 ★）。
		// ★ ★ 顺序与 SQL 终端 SELECT **逐位同序** ★（列序钉盯着 ★）。
		&b.BlockedByNodeProbeTransient,
		&b.BlockedByNodeProbePermanent,
		// ★ node_probe 瞬时子族的退避到期时刻（最后一列 ★）。
		&b.NodeProbeRecoverAtUnix,
	}
}

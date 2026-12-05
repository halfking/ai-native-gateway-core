// provider/candidate_tenant_scope.go —— ★ 候选与归因的**租户口径**共享件（2026-12-05 L350 轮）
//
// # 为什么要有这个文件
//
// ★ 现象（S06 实测复现，权威镜像 lgw-mock-only-gateway:local 2026-12-05T00:14Z）：
// ★ 零候选出口给客户端回 **403 permission_error**，响应体逐字为
// ★   cause="provider_not_in_tenant"
// ★   message="... every candidate for it is blocked (providers belong to another tenant)."
// ★ 而被指的供应商**就在请求自己的租户里**（mock 栈四家 mock-vendor-* 的
// ★ providers.tenant_id 全是 'default'）⇒ **「属于另一个租户」是虚构的**。
//
// ★ 两个事实凑成了这个假归因（均已实测，不是读码推演）：
// ★ ① **请求没有租户**：mock 栈的静态数据面键（LLM_GATEWAY_API_KEY）不经 DB 校验器
// ★    （compose 从未设 LLM_GATEWAY_SECRET_KEY ⇒ KeyVerifier.Enabled() 为假 ⇒
// ★    keyInfo 为 nil ⇒ 请求租户为空串）⇒ 运行时日志 routing_resolve tenant_id=""。
// ★ ② **两条 SQL 对「空租户」的处理不一致**：
// ★    · 候选 SQL（client.go#loadCandidatesByModalityDB）把空租户**回落成 'default'**
// ★      ⇒ 照样拿到那 4 条 'default' 租户的 offer；
// ★    · 归因 SQL（candidate_empty_diag.go）**没有回落**，$2 原样传空串
// ★      ⇒ 谓词「p_tenant_id IS DISTINCT FROM 空串」对 'default' 的行**恒真**
// ★      ⇒ 「其他租户」这道闸把**全部** offer 算进去 ⇒ 命中数最大 ⇒ 排到主因。
// ★    客户端于是收到一条「你无权访问这些供应商」的错误，而真实原因
// ★    （凭据被上游 429 风暴打成 availability_state='rate_limited' ⇒ 不可路由）
// ★    **一个字都没出现在归因里**（诊断的闸集合不含 availability_state）。
//
// ⇒ 所以本文件把**租户可用性判定**与**空租户回落**收成两个共享件，
// ★   候选 SQL 与归因 SQL **同时引用** ⇒ 口径不再可能分叉（分叉即编译期可见）。
//
// # 共享件一：candidateTenantUsableSQL
//
// ★ 逐字取自候选 SQL 既有文本（provider/client.go 的候选查询）：
// ★   (p.tenant_id = $2 OR p.tenant_id = 'default')
// ★ 语义：**该 offer 的供应商对本次请求可用**，当且仅当它的租户是
// ★   · 请求租户本身，或
// ★   · 共享的 'default' 租户（候选 SQL 一直如此 ⇒ 'default' 租户的供应商
// ★     对任何租户的请求都可见 ⇒ **它不是「其他租户」**）。
// ★ ⇒ 归因的「其他租户」闸必须用**同一条**判定取反，否则会把「共享供应商」
// ★   误报成「别人的供应商」。
//
// # 共享件二：normalizeCandidateTenant
//
// ★ 空租户 ⇒ 'default'（与候选 SQL 既有回落**逐字一致**）。
// ★ ★ 注意口径：只判**空串**，不 trim、不改大小写 —— 候选 SQL 原来就是
// ★ 「空串才回落」，这里**逐字复制**该行为；擅自扩大回落范围会让诊断与
// ★ 候选 SQL **再次**分叉（那才是真正的口径漂移）。
package provider

// candidateTenantUsableSQL 是**候选查询**用的租户可用性判定。
//
// ★ 逐字口径：候选 SQL 既有文本 (p.tenant_id = $2 OR p.tenant_id = 'default')。
// ★ ★ 两处都引用本常量 ⇒ 归因的「其他租户」闸与候选的租户过滤**同一口径**。
const candidateTenantUsableSQL = "(p.tenant_id = $2 OR p.tenant_id = 'default')"

// candidateDiagTenantUsableSQL 是**归因查询**用的同一口径（列名换成 CTE 投影列）。
//
// ★ 与候选形态**同形**：只把列名从 p.tenant_id 换成 CTE 投影出的 p_tenant_id
// ★ （matched CTE 里 `p.tenant_id AS p_tenant_id`），语义逐字相同。
// ★ ★ 形状一致性由 provider/candidate_tenant_scope_test.go 机器钉住
// ★   （断言本常量 == 候选常量把列名替换后的结果）⇒ 口径不会各写各的。
const candidateDiagTenantUsableSQL = "(p_tenant_id = $2 OR p_tenant_id = 'default')"

// normalizeCandidateTenant 把空租户回落成 'default'。
//
// ★ 与候选 SQL 的既有回落**逐字一致**（provider/client.go 的
// ★ loadCandidatesByModalityDB 与 GetProbeCandidates 两处）。
// ★ ★ 只判空串：非空租户原样返回（不 trim、不改大小写）。
func normalizeCandidateTenant(tenantID string) string {
	if tenantID == "" {
		return "default"
	}
	return tenantID
}

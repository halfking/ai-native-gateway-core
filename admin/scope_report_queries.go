package admin

import (
	"context"
	"fmt"
)

// Every table receives the same half-open range and server-validated scope.
// IDs in request_metrics are text. The projection key includes the fact ID,
// time and tenant because request IDs alone are not unique across tenants.
const reportArgs = `WITH p AS (
 SELECT $1::timestamptz lo,$2::timestamptz hi,$3::text tenant,$4::text org,
        $5::bigint uid,$6::text zone,$7::text resource,$8::text member,
        $9::text level,$10::text subject,$11::text selected_session,$12::text origin_org,$13::bigint member_id
)`

const reportFacts = `, usage AS (
 SELECT f.tenant_id tenant, COALESCE(posting.user_id,u.id,0)::bigint user_id,
  COALESCE(` + usageOwner + `,'') username,
  ` + usageOrg + ` org_id,
  COALESCE(NULLIF(m.session_id,''),'') session_id,
  f.request_id, f.occurred_at, f.status, f.error_kind, COALESCE(NULLIF(f.raw_model_name,''),'@unknown') model,
  COALESCE(f.total_tokens,0) tokens,COALESCE(f.prompt_tokens,0) input,COALESCE(f.completion_tokens,0) output,
  COALESCE(f.credits_charged,0) credits, f.cost_amount::float8 cost, f.cost_currency currency,
  to_char(f.occurred_at AT TIME ZONE p.zone,'YYYY-MM-DD') AS day
 FROM usage_facts f CROSS JOIN p
` + usageFactsDedupJoin + usageSubjectJoin + `
 WHERE f.occurred_at>=p.lo AND f.occurred_at<p.hi AND (p.tenant='' OR f.tenant_id=p.tenant)
 AND (p.org='' OR ` + usageOrg + `=p.org)
 AND (p.origin_org='' OR COALESCE(NULLIF(` + usageOrg + `,''),'none')=p.origin_org)
 AND (p.uid=0 OR u.id=p.uid)
 AND (p.member_id IS NULL OR COALESCE(posting.user_id,u.id,0)=p.member_id)
 AND (p.member='' OR ` + usageOwner + `=p.member)
 AND (p.selected_session='' OR m.session_id=p.selected_session)
 AND (p.resource='' OR COALESCE(NULLIF(f.raw_model_name,''),'@unknown')=p.resource)
)`

const reportCalls = `, calls AS (
 SELECT c.tenant_id tenant,COALESCE(c.user_id,0)::bigint user_id,c.username,c.service,
        c.occurred_at,c.outcome,c.latency_ms,COALESCE(c.org_id::text,'') org_id
 FROM mcp_call_facts c CROSS JOIN p
 WHERE c.occurred_at>=p.lo AND c.occurred_at<p.hi AND (p.tenant='' OR c.tenant_id=p.tenant)
   AND (p.org='' OR c.org_id::text=p.org) AND (p.uid=0 OR c.user_id=p.uid)
   AND (p.member_id IS NULL OR COALESCE(c.user_id,0)=p.member_id)
   AND (p.member='' OR c.username=p.member) AND (p.resource='' OR c.service=p.resource)
)`

const reportEntries = `, entries AS (
 SELECT DISTINCT ON (l.id) l.id,l.created_at,l.entry_type,l.amount,
        CASE WHEN p.level='user' AND p.org<>'' THEN NULL ELSE l.balance_after END balance_after,l.pool,l.ref_type,l.ref_id,
        to_char(l.created_at AT TIME ZONE p.zone,'YYYY-MM-DD') AS day,
        COALESCE(l.pool,'')='subscription_quota' subscription
 FROM credit_ledger_with_current_month l CROSS JOIN p
 WHERE l.tenant_id=p.tenant AND l.created_at>=p.lo
  AND CASE p.level WHEN 'tenant' THEN COALESCE(l.pool,'') NOT IN ('org_wallet','user_wallet')
                   WHEN 'org' THEN l.pool='org_wallet' AND l.note='org_id:'||p.subject
                   WHEN 'user' THEN l.pool='user_wallet' AND l.note='user_id:'||p.subject
                    AND (p.org='' OR ` + userEntryOrg + `=p.org) END
 ORDER BY l.id,l.created_at DESC
)`

const reconcileReport = reportArgs + reportFacts + reportEntries + `,
  amounts AS (
   SELECT day,
   COALESCE(sum(amount) FILTER(WHERE NOT subscription AND entry_type IN ('topup','subscribe')),0)::bigint topups,
   COALESCE(sum(amount) FILTER(WHERE NOT subscription AND entry_type NOT IN ('topup','subscribe','consume')),0)::bigint adjustments,
   COALESCE(-sum(amount) FILTER(WHERE NOT subscription AND entry_type='consume'),0)::bigint wallet,
   COALESCE(-sum(amount) FILTER(WHERE subscription AND entry_type='consume'),0)::bigint subscription
   FROM entries CROSS JOIN p WHERE created_at<p.hi GROUP BY day
  ), charged AS (
    SELECT day,count(*) requests,sum(credits)::bigint credits FROM usage GROUP BY day
  ), balance AS (
   SELECT CASE WHEN p.level='user' AND p.org<>'' THEN NULL ELSE COALESCE(CASE p.level
    WHEN 'tenant' THEN (SELECT balance_credits FROM tenant_credit_wallets WHERE tenant_id=p.tenant)
    WHEN 'org' THEN (SELECT balance_credits FROM org_credit_wallets WHERE org_id=p.subject::bigint AND tenant_id=p.tenant)
    WHEN 'user' THEN (SELECT balance_credits FROM user_credit_wallets WHERE user_id=p.uid AND tenant_id=p.tenant)
   END,0)-COALESCE((SELECT SUM(amount) FROM entries WHERE created_at>=p.hi AND NOT subscription),0) END last_balance
   FROM p
  ), combined AS (
    SELECT day,COALESCE(requests,0) requests,COALESCE(credits,0) credits,COALESCE(topups,0) topups,
           COALESCE(adjustments,0) adjustments,COALESCE(wallet,0) wallet,COALESCE(subscription,0) subscription
    FROM amounts FULL JOIN charged USING(day)
  ), statement AS (
   SELECT *,last_balance-COALESCE(sum(topups+adjustments-wallet) OVER (ORDER BY day DESC ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING),0) closing
   FROM combined CROSS JOIN balance
  )
  SELECT day,requests,(closing-topups-adjustments+wallet)::bigint opening,topups,adjustments,wallet,subscription,
    (wallet+subscription)::bigint debited,credits,(credits-wallet-subscription)::bigint difference,closing::bigint
  FROM statement ORDER BY day DESC`

var scopeQueries = map[string]string{
	"members": reportArgs + `
 SELECT COALESCE(o.tenant_id,u.tenant_id) tenant, o.id::bigint org_id, o.name org_name, o.code org_code,
   CASE WHEN o.enabled THEN 'enabled' WHEN NOT o.enabled THEN 'disabled' END org_status,
   ow.balance_credits org_balance,ow.credit_limit_credits org_limit,ow.credit_policy org_policy,
   u.id::bigint user_id,u.username,u.display_name,u.role,
   CASE WHEN u.enabled THEN 'enabled' WHEN NOT u.enabled THEN 'disabled' END status,
   uw.balance_credits user_balance,uw.credit_limit_credits user_limit,uw.credit_policy user_policy
 FROM organizations o FULL JOIN users u ON u.tenant_id=o.tenant_id AND u.org_id=o.id
 CROSS JOIN p
 LEFT JOIN org_credit_wallets ow ON ow.org_id=o.id AND ow.tenant_id=o.tenant_id
 LEFT JOIN user_credit_wallets uw ON uw.user_id=u.id AND uw.tenant_id=u.tenant_id
 WHERE COALESCE(o.tenant_id,u.tenant_id)=p.tenant AND (p.org='' OR o.id::text=p.org) AND (p.uid=0 OR u.id=p.uid)
 ORDER BY o.name,o.id,u.username,u.id`,
	"models": reportArgs + reportFacts + ` SELECT tenant,user_id,username,model,count(*),count(*) FILTER(WHERE status='success'),
     count(*) FILTER(WHERE status<>'success' AND error_kind IN ('billing_insufficient_balance','model_forbidden','model_policy_denied','model_not_allowed')),sum(tokens)::bigint,sum(credits)::bigint FROM usage GROUP BY 1,2,3,4 ORDER BY 1,3,2,4`,
	"mcp": reportArgs + reportCalls + ` SELECT tenant,user_id,username,service,count(*),count(*) FILTER(WHERE outcome='allowed'),
    count(*) FILTER(WHERE outcome='denied'),0::bigint,0::bigint FROM calls GROUP BY 1,2,3,4 ORDER BY 1,3,2,4`,
	"calls": reportArgs + reportCalls + ` SELECT to_char(occurred_at AT TIME ZONE p.zone,'YYYY-MM-DD HH24:MI:SS') AS "time",
    c.tenant,c.org_id,c.user_id,c.username,c.service,c.outcome,c.latency_ms FROM calls c CROSS JOIN p ORDER BY occurred_at DESC,username,service`,
	"sessions": reportArgs + reportFacts + ` SELECT u.tenant,org_id,user_id,username,session_id,
    to_char(min(occurred_at) AT TIME ZONE p.zone,'YYYY-MM-DD HH24:MI:SS') first_seen,
    to_char(max(occurred_at) AT TIME ZONE p.zone,'YYYY-MM-DD HH24:MI:SS') last_seen,
    string_agg(DISTINCT model,', ' ORDER BY model) models,count(*) requests,
    count(*) FILTER(WHERE status='success') success,sum(input)::bigint input,sum(output)::bigint output,
    sum(tokens)::bigint tokens,sum(credits)::bigint credits
    FROM usage u CROSS JOIN p GROUP BY 1,2,3,4,5,p.zone,CASE WHEN session_id='' THEN request_id END
    ORDER BY max(occurred_at) DESC,username,session_id`,
	"ledger": reportArgs + reportEntries + ` SELECT to_char(created_at AT TIME ZONE p.zone,'YYYY-MM-DD HH24:MI:SS') AS "time",
     entry_type,pool,amount,balance_after,ref_type,ref_id FROM entries CROSS JOIN p
     WHERE created_at<p.hi ORDER BY created_at DESC,id DESC`,
	"requests": reportArgs + reportFacts + reportEntries + `, posted AS (
    SELECT ref_id,-sum(amount)::bigint debited FROM entries CROSS JOIN p WHERE created_at < p.hi AND entry_type='consume' AND ref_type='request' GROUP BY ref_id
   ) SELECT to_char(occurred_at AT TIME ZONE p.zone,'YYYY-MM-DD HH24:MI:SS') AS "time",
     u.tenant,org_id,user_id,username,model,status,tokens,credits,COALESCE(debited,0) debited,
     (credits-COALESCE(debited,0))::bigint difference,cost,currency,request_id,session_id
   FROM usage u CROSS JOIN p LEFT JOIN posted ON posted.ref_id=u.request_id
   ORDER BY occurred_at DESC,request_id`,
	"reconcile": reconcileReport,
}

func (h *Handler) loadScopeTable(ctx context.Context, s reportScope, kind, metric string, args []any) (scopeTable, error) {
	tab := scopeTable{Rows: make([][]any, 0)}
	query, ok := scopeQueries[kind]
	if !ok {
		return tab, fmt.Errorf("unknown scope report %q", kind)
	}
	rows, err := h.policyDB().Query(ctx, query+fmt.Sprintf(" LIMIT %d", reportRowLimit+1), append(args, s.Scope, s.subjectKey(), s.Session, s.OriginOrg, s.MemberID)...)
	if err != nil {
		return tab, err
	}
	defer rows.Close()
	for _, field := range rows.FieldDescriptions() {
		tab.Columns = append(tab.Columns, field.Name)
	}
	for rows.Next() {
		if len(tab.Rows) >= reportRowLimit {
			return tab, errReportSize
		}
		values, err := rows.Values()
		if err != nil {
			return tab, err
		}
		tab.Rows = append(tab.Rows, values)
	}
	if err := rows.Err(); err != nil {
		return tab, err
	}
	if kind == "models" || kind == "mcp" {
		return usageMatrix(tab.Rows, kind, metric)
	}
	return tab, nil
}

var reportLabels = map[string]string{
	"org_name": "组织", "org_code": "组织代码", "org_status": "组织状态", "org_balance": "组织余额", "org_limit": "组织信用额度", "org_policy": "组织策略",
	"display_name": "显示名", "role": "角色", "user_balance": "用户余额", "user_limit": "用户信用额度", "user_policy": "用户策略",
	"time": "时间", "tenant": "租户", "org_id": "组织 ID", "user_id": "用户 ID", "username": "用户", "model": "模型", "models": "模型",
	"session_id": "会话 ID", "request_id": "请求 ID", "first_seen": "首次请求", "last_seen": "最近请求", "requests": "请求数",
	"success": "成功", "failures": "失败", "denied": "拒绝", "input": "输入 Token", "output": "输出 Token", "tokens": "总 Token", "credits": "计费积分",
	"day": "日期", "opening": "期初余额", "topups": "充值", "adjustments": "净调整", "wallet": "钱包扣减", "subscription": "订阅扣减",
	"debited": "实扣积分", "difference": "差额", "closing": "期末余额", "cost": "上游成本", "currency": "币种", "status": "状态", "service": "MCP 服务",
	"latency_ms": "耗时 (ms)", "outcome": "结果", "entry_type": "类型", "pool": "资金池", "amount": "变动", "balance_after": "变动后余额", "ref_id": "关联编号", "ref_type": "关联类型",
}

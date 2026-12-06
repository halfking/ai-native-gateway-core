package executors

// ★★ domains/streaming/executors/executor_tenant_context_test.go
// ★★ —— ★ 租户身份「从请求上下文兜底」的守卫（★ L378 轮 ★）★★
//
// ★★ 它守的是什么 ★★
//
// ★ L370 轮登记的根因表述有误（★ L378 轮已订正 ★）：★ 「ExecParams.TenantID 从未被
// ★ 赋值」不成立 —— ★ 三个数据面都赋了值 ★ ★ 而真正的断点是「★ keyInfo == nil 时
// ★ chat 面赋空串、★ responses／messages 面赋 "default" ★」⇒ ⇒ 同一个仓里两种
// ★ nil 约定 ★ ⇒ ⇒ 空租户 ⇒ ⇒ 派发旅程快照被整条丢弃 ＋ provider_call_attempts
// ★ 连带丢 tenant_id／request_id／traffic_class ★
//
// ★ ⇒ L378 轮在**执行器这一个收口处**（Execute）做兜底：★ 租户为空时从请求上下文取
// ★ ⇒ ★ 本文件钉住那条兜底的**五条判据** ★★

import (
	"net/http/httptest"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/session"
)

func TestTenantFromRequestContext(t *testing.T) {
	cases := []struct {
		name      string
		ctx       tenantCtxSetup
		current   string
		want      string
		noRequest bool
	}{
		{
			name:    "① 上下文里有租户 ⇒ 接进 ExecParams",
			ctx:     tenantCtxSetup{stamped: "tenant-x", stampedPresent: true},
			current: "",
			want:    "tenant-x",
		},
		{
			// ★ session 包的既有兜底：★ 上下文里压根没盖过租户 ⇒ 返回 "default" ★
			// ★ 而这正是「★ keyInfo == nil ⇒ chat 面赋空串 ★」那半边要补齐的值 ★
			name:    "② 上下文没有租户 ⇒ 回落 default（★ 与 responses／messages 面对齐 ★）",
			ctx:     tenantCtxSetup{stamped: ""},
			current: "",
			want:    "default",
		},
		{
			// ★ 上下文**盖过**租户、★ 但盖的是空串 ⇒ ★ 真·无租户 ⇒ **保持空串** ★
			// ★ ⇒ ★ 这一条是「★ 不能把真·无租户硬说成 default ★」的护栏 ★
			name:    "③ 上下文盖了空租户 ⇒ 保持空串（★ 不硬塞 default ★）",
			ctx:     tenantCtxSetup{stamped: "", stampedPresent: true},
			current: "",
			want:    "",
		},
		{
			name:    "④ 已有租户 ⇒ 原样保留（★ 生产常态零行为变化 ★）",
			ctx:     tenantCtxSetup{stamped: "tenant-x", stampedPresent: true},
			current: "tenant-y",
			want:    "tenant-y",
		},
		{
			name:      "⑤ 没有请求对象 ⇒ 不动（★ 不 panic ★）",
			ctx:       tenantCtxSetup{stamped: "tenant-x"},
			current:   "",
			want:      "",
			noRequest: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params := &ExecParams{TenantID: tc.current}
			if !tc.noRequest {
				req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
				ctx := req.Context()
				if tc.ctx.stampedPresent {
					ctx = session.SetTenantID(ctx, tc.ctx.stamped)
				}
				params.R = req.WithContext(ctx)
			}
			tenantFromRequestContext(params)
			if params.TenantID != tc.want {
				t.Fatalf("租户兜底后 ＝ %q、★ 期望 %q ★", params.TenantID, tc.want)
			}
		})
	}
}

// tenantCtxSetup 描述「★ 请求上下文里有没有租户 ★」。
type tenantCtxSetup struct {
	// stamped：盖进上下文的租户值。
	stamped string
	// stampedPresent：是否**真的盖过**这个值（★ 区分「盖了空串」与「压根没盖」 ★）。
	stampedPresent bool
}

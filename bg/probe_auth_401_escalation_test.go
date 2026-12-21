package bg

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// ─────────────────────────────────────────────────────────────────────────────
// 2026-12-21 L458／第 327 轮 —— HTTP 401 探针失败**升不到凭据面**
//
// 现象（211 真库只读，2026-12-21 20:4x）：
//
//   · 凭据 39（apigpt 族）：近 24h 探针 205 次，**205 次全部 http_401**，
//     成功 **0** 次；自 2026-12-07 19:52 起**一次都没成功过**（3369 轮 0 成功）。
//   · 凭据 71：同形（205/205 = 401，0 成功）。
//   · 凭据 48 / 28：同形（166/166、90/90 = 401）。
//   · 而这四个凭据的**凭据面**仍写 `availability_state='ready'`、
//     `quota_state='ok'`、`health_status='healthy'`。
//   ⇒ 绑定面被探针拉黑（`probe_http_401`），**凭据面却说「一切正常」**。
//
// 机制（代码路径逐段核对）：
//
//  ① `node_probe.go` / `probe_service.go` 的凭据面落账门是
//
//     kind := probeOutcomeKind(direct); if isAuthProbeKind(kind) && attempt >= 2 { ... }
//
//  ② `probeOutcomeKind` → `classifyProbeOutcomeKind(errCode, httpStatus, responseBody)`：
//
//     kind := classifyProbeErrCode(errCode)          // errCode="http_401" ⇒ **无匹配** ⇒ 返回 ""
//     if !quotaProbeHTTPStatuses[httpStatus] { return kind }   // 401 ∉ {402,403,429} ⇒ **提前返回 ""**
//
//  ③ 于是 kind == "" ⇒ `isAuthProbeKind("")` == false ⇒ **凭据面永不落账**。
//
// ★ 为什么这是真缺陷、而不是「401 本来就该按绑定级处理」★：
//
//   · 绑定级拉黑只覆盖**被探的那一个模型**（9 个模型对 39）⇒ 同凭据的其它模型
//     仍会被路由选中 ⇒ 业务侧继续打同一把已被上游拒绝的 key。
//   · 而 `errorsx.ClassifyResponseStatus` **明确把 401/403 判成 KindAuth**
//     （凭据级族），`probeGatewayRoundRedundant` 也是**直接问 errorsx** 的
//     （`ClassifyErrorWithBody(direct.httpStatus, direct.responseBody)`）——
//     ⇒ **同一份 401 证据，冗余轮判据认它是凭据级、落账判据不认**。
//   · 后果形态（211 实测）：凭据 39 的 9 个模型里，claude-opus-5-5 的唯一
//     可路由绑定就是 39 ⇒ 凭据面不落账 ⇒ 凭据始终 `ready` ⇒ 路由始终选中它
//     ⇒ 业务侧持续拿到 no_candidate / 401 ⇒ **恢复通道永不关闭**。
//
// 本文件钉死「401 必须升到凭据面」这条契约（修复前会红）。
// ─────────────────────────────────────────────────────────────────────────────

// TestProbeOutcomeKindTreatsHTTP401AsAuthFamily 钉死 401 的归族。
//
// ★ 修复前的形态 ★：`classifyProbeErrCode("http_401")` 无匹配 ⇒ ""；
// 而 `quotaProbeHTTPStatuses` 不含 401 ⇒ `classifyProbeOutcomeKind` 在
// 「只值得为配额状态码花一次正则」那道门里提前返回 "" ⇒ 归族失败。
func TestProbeOutcomeKindTreatsHTTP401AsAuthFamily(t *testing.T) {
	cases := []struct {
		name     string
		round    nodeProbeRoundResult
		wantKind errorsx.ErrorKind
		wantAuth bool
	}{
		{
			name:     "http_401 直连轮",
			round:    nodeProbeRoundResult{errCode: "http_401", httpStatus: 401, responseBody: `{"error":{"message":"Invalid token"}}`},
			wantKind: errorsx.KindAuth,
			wantAuth: true,
		},
		{
			name:     "http_401 + API key disabled 正文",
			round:    nodeProbeRoundResult{errCode: "http_401", httpStatus: 401, responseBody: `{"code":"API_KEY_DISABLED","message":"API key is disabled"}`},
			wantKind: errorsx.KindAuth,
			wantAuth: true,
		},
		{
			name:     "http_403 纯鉴权（无配额体）⇒ 鉴权族",
			round:    nodeProbeRoundResult{errCode: "http_403", httpStatus: 403, responseBody: `{"status":403,"title":"Forbidden","detail":"Authorization failed"}`},
			wantKind: errorsx.KindAuth,
			wantAuth: true,
		},
		{
			// ★ 配额体优先于状态码（既有契约，node_probe_quota_verdict_test.go
			//   钉住）——403 带 INSUFFICIENT_BALANCE 是**配额**族，不是鉴权族。
			name:     "http_403 + 配额体 ⇒ 仍是配额族（不得被鉴权族抢走）",
			round:    nodeProbeRoundResult{errCode: "http_403", httpStatus: 403, responseBody: `{"code":"INSUFFICIENT_BALANCE","message":"Insufficient account balance"}`},
			wantKind: errorsx.KindQuotaPermanent,
			wantAuth: false,
		},
		{
			// ★ 211 实测 320 条/24h：403 + 「无权访问 免费分组」是**模型级**
			//   （errorsx 归 model_unavailable）⇒ **不得**升凭据面。
			name:     "http_403 + 分组权限正文 ⇒ 模型级，不升凭据面",
			round:    nodeProbeRoundResult{errCode: "http_403", httpStatus: 403, responseBody: `{"error":{"code":"","message":"无权访问 免费分组 分组 ()","type":"new_api_error"}}`},
			wantKind: "",
			wantAuth: false,
		},
		{
			name:     "404 仍不是鉴权族（绑定/协议族）",
			round:    nodeProbeRoundResult{errCode: "http_404", httpStatus: 404},
			wantKind: "",
			wantAuth: false,
		},
		{
			name:     "429 仍是限流族（不是鉴权族）",
			round:    nodeProbeRoundResult{errCode: "http_429", httpStatus: 429},
			wantKind: errorsx.KindRateLimit,
			wantAuth: false,
		},
		{
			name:     "500 仍是上游族",
			round:    nodeProbeRoundResult{errCode: "http_500", httpStatus: 500},
			wantKind: errorsx.KindUpstreamDown,
			wantAuth: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := probeOutcomeKind(tc.round)
			if tc.wantKind != "" && got != tc.wantKind {
				t.Fatalf("probeOutcomeKind = %q, want %q (round=%+v)", got, tc.wantKind, tc.round)
			}
			if gotAuth := isAuthProbeKind(got); gotAuth != tc.wantAuth {
				t.Fatalf("isAuthProbeKind(%q) = %v, want %v", got, gotAuth, tc.wantAuth)
			}
		})
	}
}

// TestProbeOutcomeKindAuthEscalationIsReachableFromErrCodeOnly 钉住
// 「只有 errCode、没有 httpStatus」这一路也能归鉴权族。
//
// ★ 为什么单独钉 ★：探针的两条写入路径（legacy tick 与统一队列）传进来的
// round 形态**不一样**——有的路径只带 errCode（`http_401`）不带 httpStatus。
// 若只按 status 归族，那条路径仍然归不出鉴权族 ⇒ 凭据面照样不落账。
func TestProbeOutcomeKindAuthEscalationIsReachableFromErrCodeOnly(t *testing.T) {
	got := probeOutcomeKind(nodeProbeRoundResult{errCode: "http_401"})
	if !isAuthProbeKind(got) {
		t.Fatalf("probeOutcomeKind(errCode-only http_401) = %q, want an auth-family kind", got)
	}
}

// TestClassifyProbeErrCodeRecognizesAuthStatusCodes 钉死 errCode 词表。
//
// ★ 注意 ★：**403 不在本表内** —— 403 的鉴权族必须由**正文**判定，
// 否则会盖掉「403 + 配额体 ⇒ 配额族」这条既有契约。
func TestClassifyProbeErrCodeRecognizesAuthStatusCodes(t *testing.T) {
	for _, code := range []string{"http_401", "401"} {
		if got := classifyProbeErrCode(code); !isAuthProbeKind(got) {
			t.Errorf("classifyProbeErrCode(%q) = %q, want an auth-family kind", code, got)
		}
	}
	if got := classifyProbeErrCode("http_403"); isAuthProbeKind(got) {
		t.Errorf("classifyProbeErrCode(\"http_403\") = %q, want NOT an auth-family kind "+
			"(403 must be classified from the body so quota bodies still win)", got)
	}
}

package streaming

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// readFileForContractTest 读取同目录源文件（源码契约钉测用）。
func readFileForContractTest(name string) (string, error) {
	b, err := os.ReadFile(filepath.Join(".", name))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// 2026-12-03 211 在役取证轮：普通流式 chat（非 Goal 会话）遇到上游瞬态失败
// （429 候选全耗尽 / 上游 200 后 0-chunk 断流）时直接把终态错误抛给客户端——
// goal retry 循环是现成的恢复通道（退避 + writeThinking 提示 + 取消传播），
// 但被 `goalRetryActive` 门挡住，普通请求 Enabled=false ⇒ MaxRetries=0。
//
// 本轮交付 `TransientChatRetryPolicy`：普通流式请求的**内建保守档**
// （不读租户设置、不受 cost_mode 影响），专吃 isRetriableError 判真的瞬态类。
// 非流式请求不启用（终态错误直接呈现，现状不变）。

// TestTransientChatRetryPolicy 钉住普通流式 chat 的保守档形状：
// 启用、有界（≤2 次）、总预算 ≤40s（不越过客户端典型超时）、退避有上限。
func TestTransientChatRetryPolicy(t *testing.T) {
	p := TransientChatRetryPolicy()
	require.True(t, p.Enabled, "普通流式 chat 的瞬态重试必须默认启用")
	require.Equal(t, "transient", p.CostMode, "cost_mode 必须自成一个档、不冒充 goal 三档")
	require.LessOrEqual(t, p.MaxRetries, 2, "重试预算必须有界（≤2），防上游长时间故障时挂住客户端连接")
	require.GreaterOrEqual(t, p.TotalTimeout, time.Second, "总预算必须为正")
	require.LessOrEqual(t, p.TotalTimeout, 45*time.Second, "总预算不得越过客户端典型读超时（50-60s）")
	require.Greater(t, p.BaseDelay, time.Duration(0), "退避基数必须为正")
	require.GreaterOrEqual(t, p.MaxDelay, p.BaseDelay, "退避上限不得小于基数（Normalize 合同）")
}

// TestTransientChatRetryPolicyDeterministic 钉住：每次调用返回同一形状——
// 它是内建档不是可变配置，不许有隐藏状态。
func TestTransientChatRetryPolicyDeterministic(t *testing.T) {
	require.Equal(t, TransientChatRetryPolicy(), TransientChatRetryPolicy())
}

// TestTransientChatRetryPolicyNormalizeSafe 钉住：内建档必须过 Normalize
// 仍保持启用且有预算（防未来字段改动让 Normalize 把 Enabled 弄丢）。
func TestTransientChatRetryPolicyNormalizeSafe(t *testing.T) {
	got := TransientChatRetryPolicy().Normalize()
	require.True(t, got.Enabled)
	require.Greater(t, got.EffectiveMaxRetries(), 0, "Normalize 后必须有真实重试预算")
}

// TestTransientChatRetryWiringContract 钉住 handler 接线合同（源码契约层）：
// 接线点是巨型内联函数，直测要起完整 handler 栈；这里钉住三个结构事实——
// ① `!goalRetryActive` 分支里 isStream 走内建档、非流式仍 Enabled=false；
// ② 内建档分支在 recordGoalRetryPolicyResolution 之前赋值（读数不错位）；
// ③ 语义首帧压制（goal_retry_suppressed_after_stream_commit）仍在循环里
//
//	——它是不许被新档绕过的安全闸。接线代码被删/被改 ⇒ 本用例红。
func TestTransientChatRetryWiringContract(t *testing.T) {
	src, err := readFileForContractTest("handler.go")
	require.NoError(t, err)

	require.Contains(t, src, "TransientChatRetryPolicy()",
		"handler 必须引用内建档（接线被删 ⇒ 普通流式 chat 回到零重试）")
	require.Contains(t, src, "policySource = \"transient_chat_builtin\"",
		"内建档分支必须带可观测的 policy_source 标识（在役验证靠它）")
	// 分支顺序：非流式请求必须仍然 Enabled=false（终态错误直接呈现）。
	// 用精确子串替代正则（分支内含嵌套花括号，正则的 [^}] 会提前截断）。
	isStreamIdx := strings.Index(src, "if isStream {\n\t\t\tretryPolicy = TransientChatRetryPolicy()")
	require.GreaterOrEqual(t, isStreamIdx, 0,
		"isStream 分支必须直接赋内建档（接线被改写 ⇒ 形态漂移）")
	elseIdx := strings.Index(src[isStreamIdx:], "} else {\n\t\t\tretryPolicy.Enabled = false")
	require.GreaterOrEqual(t, elseIdx, 0,
		"else 分支必须维持 Enabled=false（终态错误直接呈现，不许被顺手放开）")
	// 语义首帧压制闸必须在（新档不许绕过它）。
	require.Contains(t, src, "goal_retry_suppressed_after_stream_commit",
		"语义首帧压制闸必须保留——新档不许在已 commit 的流上重试")
}

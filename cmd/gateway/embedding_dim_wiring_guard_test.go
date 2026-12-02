package main

import (
	"os"
	"strings"
	"testing"
)

// TestEmbeddingShadowDimNotHardcoded guards the 2026-12-03 change: the
// autoroute embedding shadow classifier's vector dimension must come from
// LLM_GATEWAY_EMBEDDING_DIM (default 1024), not a literal baked into the
// NewEmbeddingClassifier call.
//
// 背景（2026-12-02 实测）：task_type_centroids.centroid 是 vector(1024)，
// validateVector 按构造时的 dim 校验 embedding 返回长度。dim 以前硬编码 1024，
// 意味着「把分析端点换到 8b(4096 维) 等高维模型」时，所有 embedding 都会
// 校验失败、分类器静默降级 lowConfidence —— 而且没有任何 env 出口能修，
// 只能改代码重发版。可配置后，env 即可对齐模型维度；默认值不变 ⇒ 未配置
// 的实例行为字节不变。
func TestEmbeddingShadowDimNotHardcoded(t *testing.T) {
	source, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)

	// ── 1) NewEmbeddingClassifier 调用点不得再传字面量维度 ──
	const callMarker = "autoroute.NewEmbeddingClassifier("
	callIdx := strings.Index(text, callMarker)
	if callIdx < 0 {
		t.Fatal("main.go: autoroute.NewEmbeddingClassifier call missing; the embedding shadow wiring may have been refactored — re-evaluate this guard")
	}
	callLine := callIdx
	if nl := strings.LastIndexByte(text[:callIdx], '\n'); nl >= 0 {
		callLine = nl + 1
	}
	lineEnd := callIdx + strings.IndexByte(text[callIdx:], '\n')
	if lineEnd < callIdx {
		lineEnd = len(text)
	}
	callText := text[callLine:lineEnd]

	// 调用的第 4 个实参必须是维度变量（embeddingDim），不是数字字面量。
	if !strings.Contains(callText, "embeddingDim)") {
		t.Fatalf("NewEmbeddingClassifier 调用未使用 embeddingDim 变量（回归为硬编码？）：\n  %s",
			strings.TrimSpace(callText))
	}
	if strings.Contains(callText, ", 1024)") || strings.Contains(callText, ",4096)") {
		t.Fatalf("NewEmbeddingClassifier 调用传了数字字面量维度（回归为硬编码）：\n  %s",
			strings.TrimSpace(callText))
	}

	// ── 2) env 读取与变量赋值必须真实存在 ──
	//
	// ⚠️ 只看「配置读取区」（env 读取到调用点之间），不看全文 ——
	// 注释/文档里提到 env 名不算接线。
	const envAnchor = "LLM_GATEWAY_ANALYSIS_ALLOW_INSECURE_LOCAL"
	anchorIdx := strings.Index(text, envAnchor)
	if anchorIdx < 0 {
		t.Fatal("main.go: LLM_GATEWAY_ANALYSIS_ALLOW_INSECURE_LOCAL anchor missing — the embedding shadow block may have moved; re-evaluate this guard")
	}
	region := text[anchorIdx:min(callIdx+200, len(text))]

	const envName = "LLM_GATEWAY_EMBEDDING_DIM"
	if !strings.Contains(region, envName) {
		t.Fatal("main.go: embedding shadow block does not read LLM_GATEWAY_EMBEDDING_DIM — dim is hardcoded again")
	}
	if !strings.Contains(region, `embeddingDim := 1024`) {
		t.Fatal("main.go: embeddingDim default assignment (`embeddingDim := 1024`) missing — the safe default must stay explicit")
	}
	if !strings.Contains(region, "strconv.Atoi") {
		t.Fatal("main.go: LLM_GATEWAY_EMBEDDING_DIM is read but never parsed (strconv.Atoi missing) — env would be silently ignored")
	}

	// ── 3) 非法值必须告警回退，不许静默取 0 或 panic ──
	if !strings.Contains(region, "falling back to 1024") {
		t.Fatal("main.go: invalid LLM_GATEWAY_EMBEDDING_DIM must log a warning naming the fallback (falling back to 1024)")
	}

	// ── 4) 启动日志必须带上实际生效的维度 ──
	//
	// 运维排障时，「shadow enabled 但维度不对」必须能从日志一眼看出来，
	// 不用重启带打印或翻 DB。这条钉住 slog.Info 里的 dim 字段。
	const logAnchor = "autoroute: embedding shadow enabled"
	logIdx := strings.Index(text, logAnchor)
	if logIdx < 0 {
		t.Fatal("main.go: 'autoroute: embedding shadow enabled' log line missing — re-evaluate this guard")
	}
	logLineEnd := logIdx + strings.IndexByte(text[logIdx:], '\n')
	if logLineEnd < logIdx {
		logLineEnd = len(text)
	}
	if !strings.Contains(text[logIdx:logLineEnd], `"dim", embeddingDim`) {
		t.Fatal("main.go: 'embedding shadow enabled' log must include the effective dim (\"dim\", embeddingDim)")
	}
}

// TestEmbeddingDimEnvDocExists 钉住 env sample：新 env 必须写进
// envs.samples/03-integrations.env.sample，否则只有读代码才知道它存在
// —— 「可配」没有文档等于没配。
func TestEmbeddingDimEnvDocExists(t *testing.T) {
	const sample = "../envs.samples/03-integrations.env.sample"
	b, err := os.ReadFile(sample)
	if err != nil {
		t.Skipf("envs.samples/03-integrations.env.sample 不可读（仓库布局变化？）：%v", err)
	}
	text := string(b)
	if !strings.Contains(text, "LLM_GATEWAY_EMBEDDING_DIM=1024") {
		t.Fatal("envs.samples/03-integrations.env.sample 缺少 LLM_GATEWAY_EMBEDDING_DIM=1024 条目 —— 新 env 必须进 sample，否则没人知道它可配")
	}
	// sample 里必须说明「换维度要先 ALTER 列 + 重嵌」，防止有人只改 env 不改库。
	if !strings.Contains(text, "ALTER") {
		t.Fatal("envs.samples/03-integrations.env.sample 的 LLM_GATEWAY_EMBEDDING_DIM 注释必须说明换维度需先 ALTER vector 列 + 全量重嵌")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

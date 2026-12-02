package localservice

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// fakeRuntimeServer 造一个「某种运行时」的假服务。
//
// ★ 指纹判据是**响应形状**（不是端口、不是 UA）⇒ 假服务只要把路径与 JSON
//
//	形状摆对，就能当真的用 —— 这也正是探测逻辑的可测点。
func fakeRuntimeServer(t *testing.T, paths map[string]any) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	for path, body := range paths {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal fake body for %s: %v", path, err)
		}
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(payload)
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func serverRoot(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server url %q: %v", srv.URL, err)
	}
	host, portStr, ok := strings.Cut(u.Host, ":")
	if !ok {
		t.Fatalf("server host %q 缺端口", u.Host)
	}
	return "http://" + host + ":" + portStr
}

// TestProbeRecognizesOllama —— ollama 的原生面（/api/tags）必须**优先**被认出。
func TestProbeRecognizesOllama(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/api/tags": map[string]any{
			"models": []any{
				map[string]any{"name": "qwen3.5-4b"},
				map[string]any{"name": "qwen3:30b-a3b"},
			},
		},
		"/api/version": map[string]any{"version": "0.40.18"},
		"/v1/models": map[string]any{
			"object": "list",
			"data": []any{
				map[string]any{"id": "qwen3.5-4b"},
				map[string]any{"id": "qwen3:30b-a3b"},
			},
		},
	})
	res := Probe(context.Background(), srv.Client(), serverRoot(t, srv))
	if !res.Recognized {
		t.Fatalf("Probe 未认出 ollama：%s", res.Reason)
	}
	if res.Service.Kind != KindOllama {
		t.Errorf("Kind = %q，want %q", res.Service.Kind, KindOllama)
	}
	if got, want := len(res.Service.Models), 2; got != want {
		t.Errorf("模型数 = %d，want %d（%v）", got, want, res.Service.Models)
	}
	if res.Service.Version != "0.40.18" {
		t.Errorf("Version = %q，want 0.40.18", res.Service.Version)
	}
}

// TestProbeRecognizesLlamaCPP —— llama.cpp 的 /props（model_path）是决定性判据。
func TestProbeRecognizesLlamaCPP(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/props":     map[string]any{"model_path": "/models/qwen3.gguf", "model_type": "qwen3"},
		"/v1/models": map[string]any{"object": "list", "data": []any{map[string]any{"id": "qwen3.gguf"}}},
		"/health":    map[string]any{"status": "ok"},
	})
	res := Probe(context.Background(), srv.Client(), serverRoot(t, srv))
	if !res.Recognized {
		t.Fatalf("Probe 未认出 llama.cpp：%s", res.Reason)
	}
	if res.Service.Kind != KindLlamaCPP {
		t.Errorf("Kind = %q，want %q", res.Service.Kind, KindLlamaCPP)
	}
}

// TestProbeRecognizesLMStudio —— LM Studio 的 /api/v0/models 是决定性判据。
func TestProbeRecognizesLMStudio(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/api/v0/models": map[string]any{"data": []any{map[string]any{"id": "local-model"}}},
		"/v1/models":     map[string]any{"object": "list", "data": []any{map[string]any{"id": "local-model"}}},
	})
	res := Probe(context.Background(), srv.Client(), serverRoot(t, srv))
	if !res.Recognized {
		t.Fatalf("Probe 未认出 LM Studio：%s", res.Reason)
	}
	if res.Service.Kind != KindLMStudio {
		t.Errorf("Kind = %q，want %q", res.Service.Kind, KindLMStudio)
	}
}

// TestProbeRecognizesVLLM —— vLLM 的 /version 回 JSON version。
func TestProbeRecognizesVLLM(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/version":   map[string]any{"version": "0.6.0.post1"},
		"/v1/models": map[string]any{"object": "list", "data": []any{map[string]any{"id": "meta-llama/Llama-3"}}},
	})
	res := Probe(context.Background(), srv.Client(), serverRoot(t, srv))
	if !res.Recognized {
		t.Fatalf("Probe 未认出 vLLM：%s", res.Reason)
	}
	if res.Service.Kind != KindVLLM {
		t.Errorf("Kind = %q，want %q", res.Service.Kind, KindVLLM)
	}
}

// TestProbeRecognizesMLX —— MLX 认不出更专门的路径时靠 /health 兜底。
func TestProbeRecognizesMLX(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/health":    map[string]any{"status": "ok"},
		"/v1/models": map[string]any{"object": "list", "data": []any{map[string]any{"id": "mlx-community/Qwen"}}},
	})
	res := Probe(context.Background(), srv.Client(), serverRoot(t, srv))
	if !res.Recognized {
		t.Fatalf("Probe 未认出 MLX：%s", res.Reason)
	}
	if res.Service.Kind != KindMLXLM {
		t.Errorf("Kind = %q，want %q", res.Service.Kind, KindMLXLM)
	}
}

// TestProbeRecognizesMacosSayByPayloadOwner —— macOS say TTS 垫片靠**载荷自报**
// 认出（★ 2026-12-02 第 155 轮实测 ★）。
//
// ★ 载荷逐字取自真机（★ 宿主 :8086 ★）：
//
//	{"object":"list","data":[{"id":"tts-macos-say","object":"model",
//	 "owned_by":"macos-say","capabilities":{"audio_output":true}}]}
//
// ★ 而它 /props、/version、/api/v0/models、/api/tags **全 404**（★ 路径一条都
//
//	判不出来 ★）⇒ ★ 唯一能认出它的就是载荷自报 ⇒ ★ 而它 /health 回 200 ⇒
//	⇒ 若没有这条判据、★ 它会被「/health ⇒ MLX」抢走 ⇒ ⇒ **TTS 被认成 MLX**
func TestProbeRecognizesMacosSayByPayloadOwner(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/v1/models": map[string]any{
			"object": "list",
			"data": []any{
				map[string]any{
					"id":       "tts-macos-say",
					"object":   "model",
					"owned_by": "macos-say",
					"capabilities": map[string]any{
						"audio_output": true,
					},
				},
			},
		},
		"/health": map[string]any{
			"status":  "ok",
			"model":   "tts-macos-say",
			"formats": []any{"aac", "m4a", "wav"},
		},
	})
	res := Probe(context.Background(), srv.Client(), serverRoot(t, srv))
	if !res.Recognized {
		t.Fatalf("Probe 未认出 macOS say 垫片：%s", res.Reason)
	}
	if res.Service.Kind != KindMacosSay {
		t.Errorf("Kind = %q，want %q（★ 载荷自报 owned_by=macos-say ⇒ 不该落进 MLX ★）",
			res.Service.Kind, KindMacosSay)
	}
	if len(res.Service.Models) != 1 || res.Service.Models[0] != "tts-macos-say" {
		t.Errorf("模型清单 = %v，want [tts-macos-say]", res.Service.Models)
	}
}

// TestProbeHealthOnlyServiceIsNotMacosSay —— **负控**：★ 只回 200 的 /health、
// 载荷里没有 macos-say 标记 ⇒ ⇒ **绝不能**判成 macos-say ★。
//
// ★ 这条守住「载荷自报」的判据强度：★ owned_by 对不上就当没有 ★
func TestProbeHealthOnlyServiceIsNotMacosSay(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/v1/models": map[string]any{
			"object": "list",
			"data": []any{
				map[string]any{"id": "some-model", "owned_by": "somebody-else"},
			},
		},
		"/health": map[string]any{"status": "ok"},
	})
	res := Probe(context.Background(), srv.Client(), serverRoot(t, srv))
	if !res.Recognized {
		t.Fatalf("Probe 未认出 OpenAI 兼容服务：%s", res.Reason)
	}
	if res.Service.Kind == KindMacosSay {
		t.Errorf("Kind = %q，★ 载荷里没有 macos-say 标记 ⇒ 不该判成它 ★", res.Service.Kind)
	}
	if res.Service.Kind != KindMLXLM {
		t.Errorf("Kind = %q，want %q（★ 既有 MLX 路径不许回归 ★）", res.Service.Kind, KindMLXLM)
	}
}

// TestProbeGenericOpenAICompatible —— 认得出「是本地推理服务」但认不出家数时，
// 必须落到 openai-compatible（**不是失败**）—— 这样它还能被报告。
func TestProbeGenericOpenAICompatible(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/v1/models": map[string]any{"object": "list", "data": []any{map[string]any{"id": "m"}}},
	})
	res := Probe(context.Background(), srv.Client(), serverRoot(t, srv))
	if !res.Recognized {
		t.Fatalf("Probe 未认出 OpenAI 兼容服务：%s", res.Reason)
	}
	if res.Service.Kind != KindOpenAICompat {
		t.Errorf("Kind = %q，want %q", res.Service.Kind, KindOpenAICompat)
	}
}

// TestProbeNotALocalService —— 端口上跑的是别的东西 ⇒ 明确「没认出来」，不是错误。
func TestProbeNotALocalService(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("404 page not found"))
	}))
	t.Cleanup(srv.Close)

	res := Probe(context.Background(), srv.Client(), serverRoot(t, srv))
	if res.Recognized {
		t.Fatalf("不该认出来，却认成了 %q", res.Service.Kind)
	}
	if res.Reason == "" {
		t.Error("没认出来时必须给出原因（报告要靠它解释「为什么这个端口没用」）")
	}
}

// TestProbeAcceptsBaseURLWithV1Suffix —— 调用方手里的 base_url 常带 /v1，
// 探测器必须能吃下这种形态（否则同一个服务会被当成「没模型端点」）。
func TestProbeAcceptsBaseURLWithV1Suffix(t *testing.T) {
	srv := fakeRuntimeServer(t, map[string]any{
		"/api/tags":  map[string]any{"models": []any{map[string]any{"name": "m"}}},
		"/v1/models": map[string]any{"object": "list", "data": []any{map[string]any{"id": "m"}}},
	})
	res := Probe(context.Background(), srv.Client(), serverRoot(t, srv)+"/v1")
	if !res.Recognized {
		t.Fatalf("带 /v1 后缀的 base_url 不该被拒：%s", res.Reason)
	}
}

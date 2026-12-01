package frontendcontractguard

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// ★★★ **L224 轮迁移证明：★ 派生形状必须与旧「手写真值」逐字相等 ★★★
//
// ★ 旧形态：★ 登记里有一份**手写的 Go 顶层键集**（★ `Expect` ★）★
// ★ 新形态：★ 登记里**没有**手写键集 ⇒ ★ Go 源码自己是真源 ★
// ★ ⇒ ★ 本测试证明：**删除手写真值不改变任何一条判定的结论** ★
// ★ ⇒ ★ 也就是「真源归一」这一步**没有丢判据能力** ★
func TestGoResponseShapeGoldenParity(t *testing.T) {
	root, _ := os.Getwd()
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			break
		}
		root = filepath.Dir(root)
	}
	// ★ 旧登记里的手写键集（★ 逐字抄自 L223 轮的 `Expect` ★）★★
	old := map[string][]string{
		"admin/memora_handlers.go#handleMemoraStatus": {
			"base_url", "connected", "enabled", "last_error",
			"security_event_sink", "security_pattern_sync", "sink", "sink_paused",
		},
		"admin/memora_handlers.go#handleSessionMessages": {
			"hours", "message_count", "messages", "request_count",
			"scoped_session_id", "session_id", "task_id",
			"total_completion_tokens", "total_cost_usd", "total_prompt_tokens",
		},
		"admin/proxy.go#healthCheckProxyNode": {
			"detail", "dialable", "error", "health_status", "id",
			"ok", "reason", "response_time_ms", "status",
		},
		"admin/proxy.go#healthCheckProxySubscription": {
			"avg_latency_ms", "failed_count", "max_latency_ms", "ok",
			"ok_count", "skipped", "subscription_id", "total",
		},
		"admin/proxy.go#handleProxyHealthCheckAll": {
			"avg_latency_ms", "failed_count", "max_latency_ms", "ok",
			"ok_count", "skipped", "total",
		},
		"admin/turns_filter_options.go#handleTurnsFilterOptions": {
			"clients", "models", "owners", "projects",
			"providers", "status_codes", "tags", "tasks",
		},
		"admin/logs.go#handleLogsRoot": {
			"aggregate", "count", "items", "lane",
			"query_window_end", "query_window_start", "source", "traffic_lane",
		},
		"admin/memora_handlers.go#handleMemoraContext": {
			"extracted_at", "facts", "facts_search_error", "facts_visible",
			"facts_written", "hours", "latest_model", "readable_blocks",
			"request_count", "scoped_session_id", "task_id", "title", "user_id",
		},
		"admin/proxy.go#handleProxyStatus": {
			"active_subscriptions", "by_protocol", "dialable_count", "healthy_count",
			"node_count", "policy", "regions", "regions_error",
			"selected_node", "selection_error", "subscription_count",
			"swap_state", "unhealthy_count", "warning",
		},
		"admin/routing.go#handleRoutingCandidateBindingReorder": {
			"canonical_id", "expected_revision", "items", "message", "raw_model", "scope",
		},
		"admin/topology_providers_today.go#handleTopologyProvidersToday": {
			"day_utc", "degraded", "error_code", "generated_at", "items",
			"rollup_cadence", "source_high_watermark", "tenant_scope", "totals",
			"window", "window_start_utc",
		},
		"admin/topology_models_today.go#handleTopologyModelsToday": {
			"day_utc", "degraded", "error_code", "generated_at", "items",
			"rollup_cadence", "source_high_watermark", "tenant_scope",
			"total_requests", "truncated", "window",
		},
		"admin/topology_clients_today.go#handleTopologyClientsToday": {
			"day_utc", "degraded", "error_code", "generated_at", "items",
			"rollup_cadence", "source_high_watermark", "tenant_scope",
			"total_requests", "truncated", "window", "window_start_utc",
		},
	}
	seen := map[string]bool{}
	// ★★★ **★ 门侧口径的形状（★ L242 轮 ★）★★★：
	//
	//	★ 走 `contractSourceShapes`（★ 门侧 C9 用的**同一个实现** ★）★
	//	★ ⇒ ★ 「每个登记来源都必须可提取且非空」这条检查、★ **与门测的是同一件事** ★★
	//
	// ★★★ **★ 为什么原来那条检查是**测错了东西**（★ 本轮实测到 ★）★★★：
	//
	//	★ 原来它用「**单文件 ＋ 不裁剪**」⇒ ★ 而**路径分发器**在这个口径下 ★
	//	  ★ 两个分支**互斥** ⇒ ★ 交集为空 ⇒ ★ 形状**整个是空的** ★
	//	★ ⇒ ★ 于是那条检查在「**登记了一个分发器**」时必然红、★ 而红的原因与提取器无关 ★
	//	★ ⇒ ⇒ ★ 口径必须与门侧**同源**（★ L233 轮那条教训 ★）★★
	r := NewRepo(root)
	gateShapes := map[string][]goResponseShape{}
	for _, c := range endpointContracts {
		ss, err := r.contractSourceShapes(c)
		if err != nil {
			t.Fatalf("★ 取 %s 的门侧形状失败: %v", c.ID, err)
		}
		for _, s := range ss {
			key := s.Source.File + "#" + s.Source.Func
			gateShapes[key] = append(gateShapes[key], s.Shape)
		}
	}
	for _, c := range endpointContracts {
		for _, s := range c.GoSources {
			key := s.File + "#" + s.Func
			seen[key] = true
			// ★★★ **★ ① 每个登记来源：★ 按**门侧口径**必须可提取且非空 ★★★**：★
			union := map[string]bool{}
			for _, sh := range gateShapes[key] {
				for _, k := range sh.All() {
					union[k] = true
				}
			}
			if len(union) == 0 {
				t.Errorf("★ %s：★ 按**门侧口径**（★ 包级 ＋ 按路径裁剪 ★）提取出的顶层键集是**空的**"+
					"（★ 提取器失灵、★ 或响应真的是空的 ★）", key)
			}
			want, ok := old[key]
			if !ok {
				// ★★ **不在人工核对基线里的来源**（★ L224 轮机器挑的那批 ★）★★
				// ★ ⇒ ★ 上面那条（★ 门侧口径下非空 ★）**就是它全部的要求** ★★
				continue
			}
			// ★★★ **★ ② 基线对比仍用「单文件 ＋ 不裁剪」口径 ★★★**：
			//
			//	★ 那份手写基线**就是**在那个口径下写出来的（★ L223 轮的 `Expect` ★）★
			//	★ ⇒ ★ 换口径去比它 ⇒ ★ 比的是**另一件事**（★ 且不必要 ★）★★
			b, err := os.ReadFile(filepath.Join(root, s.File))
			if err != nil {
				t.Fatalf("读 %s: %v", s.File, err)
			}
			shape, err := goResponseShapeOf(string(b), s.Func)
			if err != nil {
				t.Fatalf("提取 %s: %v", key, err)
			}
			got := shape.All()
			sort.Strings(want)
			if len(got) != len(want) {
				t.Errorf("★ %s：派生 %d 个键、★ 手写 %d 个\n  派生：%v\n  手写：%v",
					key, len(got), len(want), got, want)
				continue
			}
			for i := range got {
				if got[i] != want[i] {
					t.Errorf("★ %s：第 %d 个键不同（★ 派生 %q、★ 手写 %q ★）", key, i, got[i], want[i])
					break
				}
			}
		}
	}
	for key := range old {
		if !seen[key] {
			t.Errorf("★ 手写真值表里的 %s 在新登记里**没有对应来源**（★ 登记漏了？★）", key)
		}
	}
	t.Logf("★ 人工核对基线 %d 个来源逐字相等；★ 登记共 %d 个来源全部可提取且非空",
		len(old), len(seen))
}

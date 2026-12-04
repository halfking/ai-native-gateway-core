package backend

import (
	"strings"
	"testing"
)

// TestDecide 覆盖 Decide 的全部判定分支。
//
// 负控设计：每条负控都必须**当场**把错误配置识破 ——
// 非法 mode 若被静默回落 full，测试必须红（那正是本次要修的「配置谎言」）。
func TestDecide(t *testing.T) {
	cases := []struct {
		name       string
		plan       Plan
		wantMode   Mode
		wantSource string
		wantErr    bool
	}{
		{
			name:       "显式 full ⇒ full（explicit）",
			plan:       Plan{Mode: "full", PostgresURL: "postgres://x"},
			wantMode:   ModeFull,
			wantSource: SourceExplicit,
		},
		{
			name:       "显式 lite ⇒ lite（explicit）",
			plan:       Plan{Mode: "lite", PostgresURL: "postgres://x"},
			wantMode:   ModeLite,
			wantSource: SourceExplicit,
		},
		{
			name:       "显式值两侧空白 ⇒ 仍按显式处理（trim）",
			plan:       Plan{Mode: "  lite  "},
			wantMode:   ModeLite,
			wantSource: SourceExplicit,
		},
		{
			name:       "未配置 mode ＋ 已配 PG ⇒ 自动 full",
			plan:       Plan{PostgresURL: "postgres://llm_gateway@pg:5432/llm_gateway"},
			wantMode:   ModeFull,
			wantSource: SourceAutoFull,
		},
		{
			name:       "未配置 mode ＋ 未配 PG ⇒ 自动 lite",
			plan:       Plan{},
			wantMode:   ModeLite,
			wantSource: SourceAutoLite,
		},
		{
			name:       "未配置 mode ＋ PG URL 只有空白 ⇒ 自动 lite",
			plan:       Plan{PostgresURL: "   "},
			wantMode:   ModeLite,
			wantSource: SourceAutoLite,
		},
		{
			name:    "非法 mode ⇒ fail-closed（负控）",
			plan:    Plan{Mode: "Lite", PostgresURL: "postgres://x"},
			wantErr: true,
		},
		{
			name:    "拼错的 mode ⇒ fail-closed（负控）",
			plan:    Plan{Mode: "flul", PostgresURL: "postgres://x"},
			wantErr: true,
		},
		{
			name:       "非法 mode ＋ 显式放行 ⇒ 回落 full",
			plan:       Plan{Mode: "Lite", PostgresURL: "postgres://x", AllowInvalidFallback: true},
			wantMode:   ModeFull,
			wantSource: SourceExplicit,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Decide(tc.plan)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Decide(%+v) = %+v, want error（非法 mode 必须 fail-closed）", tc.plan, got)
				}
				// 报错文案必须点明合法值，否则运维看到报错也不知道该填什么。
				if !strings.Contains(err.Error(), "full") || !strings.Contains(err.Error(), "lite") {
					t.Fatalf("错误文案未点明合法值: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Decide(%+v) unexpected error: %v", tc.plan, err)
			}
			if got.Mode != tc.wantMode {
				t.Fatalf("mode = %q, want %q", got.Mode, tc.wantMode)
			}
			if got.Source != tc.wantSource {
				t.Fatalf("source = %q, want %q", got.Source, tc.wantSource)
			}
			if got.Note == "" {
				t.Fatalf("note 为空：每个决策都必须能被人读懂")
			}
		})
	}
}

// TestCapabilityOf 钉死能力矩阵：上层按能力降级，全靠这张表。
func TestCapabilityOf(t *testing.T) {
	lite := CapabilityOf(ModeLite)
	full := CapabilityOf(ModeFull)

	if lite.BodyInDatabase {
		t.Fatalf("lite 的正文在文件里，BodyInDatabase 必须为 false")
	}
	if !lite.DurableBodyStore {
		t.Fatalf("lite 的正文落文件且有清理保留期，DurableBodyStore 必须为 true")
	}
	if lite.SharedState {
		t.Fatalf("lite 无 Redis，跨实例共享状态不可用，SharedState 必须为 false")
	}
	if lite.Billing {
		t.Fatalf("lite 无计费面，Billing 必须为 false")
	}
	if !full.BodyInDatabase {
		t.Fatalf("full 的正文在 PG，BodyInDatabase 必须为 true")
	}
	if !full.SharedState {
		t.Fatalf("full 走 Redis，SharedState 必须为 true")
	}
	if !full.Billing {
		t.Fatalf("full 具备计费面，Billing 必须为 true")
	}
	// 未知模式必须给出全 false（无能力 ⇒ 上层按最保守路径走），
	// 而不是碰巧继承某个模式的默认值。
	if unknown := CapabilityOf(Mode("bogus")); unknown != (Capability{}) {
		t.Fatalf("未知模式的能力矩阵应为全 false, got %+v", unknown)
	}
}

// TestDecideIsDeterministic 决策必须是纯函数：同一输入恒等输出，
// 否则「启动期一次性决定」的前提不成立。
func TestDecideIsDeterministic(t *testing.T) {
	plan := Plan{PostgresURL: "postgres://x"}
	first, err := Decide(plan)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	for i := 0; i < 5; i++ {
		got, err := Decide(plan)
		if err != nil {
			t.Fatalf("Decide: %v", err)
		}
		if got != first {
			t.Fatalf("Decide 非确定: %+v vs %+v", got, first)
		}
	}
}

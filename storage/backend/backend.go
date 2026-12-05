// Package backend — 存储后端选择的【策略层】。
//
// # 为什么要有这一层
//
// 装配期此前是「模式字符串 switch + 若干半桩」：
//
//	initStorageMode(cfg, storageCfg):
//	  switch storageCfg.NormalizeMode() {
//	  case lite:  initLiteStorageMode(...)
//	  case full:  initFullHotZoneStorageMode(...)
//	  default:    // 未设置 / 非法 mode ⇒ 静默回落 full，行为零变化
//	      return nil, nil
//	  }
//
// 三个问题：
//
//  1. 【非法值与未设置不可区分】—— mode 写成 "Lite" / "lite " 之外的大小写
//     变体时，静默回落 full：网关以为自己在 lite（本地 SQLite）、实际跑的是
//     full 语义（或 DB 被禁用），现场看到的现象是「数据没落到该落的地方」。
//     静默回落 = 配置谎言。
//  2. 【没有自动切换】—— 未显式配置 mode 时，无论有没有配 PG，一律走 full；
//     而 PG 没配时 full 分支的 DB 会被 openDBWithBootRetry 置为 disabled，
//     结果是「网关起来了但没有持久化」，且启动日志里没有任何一句提示。
//  3. 【上层按模式名分支】—— 「lite 模式」在几十个调用点里被当作模式名
//     判断，而不是按【能力】判断；于是新增一种后端要改几十处。
//
// # 这一层做什么
//
//   - Decide()：纯函数，把「配置 + 运行环境事实」收敛成【一个决策 + 一条来源
//     说明】，非法值 fail-closed，未配置时按「有没有 PG」自动切换。
//   - Capability()：能力矩阵，让上层按能力降级，而不是按模式名分支。
//
// # 不做什么（边界）
//
//   - **不做运行期热切**：后端资源在装配期一次性持有并注入几十个消费方，
//     且两个后端的正文事实源不同（PG 表 vs 本地文件）⇒ 热切＝数据分叉。
//     一切后端切换都走启动期。
//   - **不替换既有 store 实现**：PG 侧的 SessionStore / BodiesStore 等仍是
//     既有实现；本包只负责「选哪个」，不负责「怎么存」。
package backend

import (
	"fmt"
	"strings"
)

// Mode 是存储模式。
type Mode string

const (
	// ModeFull 全量模式：PG17 为主事实源（Redis 承担跨实例共享状态）。
	ModeFull Mode = "full"
	// ModeLite 轻量模式：SQLite 存会话【记录】，会话【内容】落文件。
	ModeLite Mode = "lite"
)

// 决策来源（写进启动日志与 /metrics，供现场判读）。
const (
	// SourceExplicit 显式配置命中（mode ∈ {full, lite}）。
	SourceExplicit = "explicit"
	// SourceAutoFull 自动切换到 full（探测到已配置 PG）。
	SourceAutoFull = "auto-full"
	// SourceAutoLite 自动切换到 lite（未配置任何 PG URL）。
	SourceAutoLite = "auto-lite"
)

// Capability 是后端能力矩阵。
//
// 目的：让上层按【能力】降级，而不是按【模式名】分支。
// 模式名分支是当前 lite/full 语义割裂的根源 —— 新增一种后端要改几十处。
type Capability struct {
	// MultiTenant 多租户数据隔离。
	MultiTenant bool
	// SharedState 跨实例共享状态（full=Redis；lite=false ⇒ 进程内）。
	SharedState bool
	// DurableBodyStore 正文有持久保证。
	DurableBodyStore bool
	// BodyInDatabase 正文在 DB（true）还是在文件（false）。
	BodyInDatabase bool
	// Billing 计费面可用（full 依赖 PG 账本；lite 无计费面）。
	Billing bool
}

// CapabilityOf 返回该模式的能力矩阵。
func CapabilityOf(m Mode) Capability {
	switch m {
	case ModeLite:
		// lite：SQLite（记录）+ 文件（正文）+ 进程内状态；无计费面。
		return Capability{
			MultiTenant:      true,
			SharedState:      false,
			DurableBodyStore: true,
			BodyInDatabase:   false,
			Billing:          false,
		}
	case ModeFull:
		// full：PG17（记录 + 正文）+ Redis（共享状态）；计费面可用。
		return Capability{
			MultiTenant:      true,
			SharedState:      true,
			DurableBodyStore: true,
			BodyInDatabase:   true,
			Billing:          true,
		}
	default:
		return Capability{}
	}
}

// Plan 是后端选择的输入。
type Plan struct {
	// Mode 是配置里的原始 mode 字符串（未 trim 前也可，Decide 内部 trim）。
	Mode string
	// PostgresURL 是生效的 PG 连接串（用于「有没有配 PG」这一自动切换判据）。
	// 取值口径必须与主程序实际使用的 DB URL 一致，否则自动切换会判反。
	PostgresURL string
	// RedisURL 是生效的 Redis 连接串（仅记录，不参与判定）。
	RedisURL string
	// AllowInvalidFallback 允许非法 mode 回落 full 而不是 fail-closed。
	// 由 LLM_GATEWAY_STORAGE_MODE_FALLBACK=full 打开。
	AllowInvalidFallback bool
}

// Decision 是判定结果。
type Decision struct {
	// Mode 实际采用的模式。
	Mode Mode
	// Source 决策来源（见 Source* 常量）。
	Source string
	// Note 人类可读的判定说明（写进启动日志）。
	Note string
}

// Capability 返回该决策对应的能力矩阵。
func (d Decision) Capability() Capability { return CapabilityOf(d.Mode) }

// Decide 依据配置与环境事实给出存储模式决策。
//
// 判定顺序（唯一事实源）：
//
//	① 显式配置（不可被探测覆盖）
//	   mode ∈ {full, lite}            ⇒ 采用，Source=explicit
//	   mode ∉ {full, lite} 且非空      ⇒ fail-closed（除非 AllowInvalidFallback）
//	② 自动切换（mode 为空）
//	   已配置 PG URL                    ⇒ full，Source=auto-full
//	   未配置任何 PG URL                ⇒ lite，Source=auto-lite
//
// ② 的理由：**「配了 PG 就 full、没配 PG 就 lite」是当前唯一有事实支撑的
// 自动判据**。探测「PG 是否可达」并不安全 —— PG 短暂不可达时若回落 lite，
// 会把本该进 PG 的数据（含计费面）写进本地 SQLite，造成**事实源分叉**；
// 若回落 full 则是历史行为（等价于今天的静默回落），无新增风险。
// ⇒ 因此可达性不参与判定，只把「配没配」作为判据。
//
// ① 中「非法值 fail-closed」的理由：mode 拼错时的静默回落 full，等于
// 让网关在【以为自己在 A 模式】的情况下跑 B 模式。宁可启动失败并说清楚
// 正确值，也不要带着错误配置跑起来。需要临时放行时用
// LLM_GATEWAY_STORAGE_MODE_FALLBACK=full 显式声明「我知道它非法，仍要 full」。
func Decide(p Plan) (Decision, error) {
	mode := strings.TrimSpace(p.Mode)

	switch mode {
	case string(ModeFull):
		return Decision{Mode: ModeFull, Source: SourceExplicit, Note: "显式配置 full"}, nil
	case string(ModeLite):
		return Decision{Mode: ModeLite, Source: SourceExplicit, Note: "显式配置 lite"}, nil
	case "":
		// 未显式配置 ⇒ 自动切换。
		if strings.TrimSpace(p.PostgresURL) != "" {
			return Decision{
				Mode:   ModeFull,
				Source: SourceAutoFull,
				Note:   "未显式配置存储模式，但已配置 PG URL ⇒ 自动采用 full",
			}, nil
		}
		return Decision{
			Mode:   ModeLite,
			Source: SourceAutoLite,
			Note:   "未显式配置存储模式，且未配置任何 PG URL ⇒ 自动采用 lite（本地 SQLite 存记录、正文落文件）",
		}, nil
	default:
		if p.AllowInvalidFallback {
			return Decision{
				Mode:   ModeFull,
				Source: SourceExplicit,
				Note:   fmt.Sprintf("非法存储模式 %q，已按 LLM_GATEWAY_STORAGE_MODE_FALLBACK=full 回落 full", p.Mode),
			}, nil
		}
		return Decision{}, fmt.Errorf(
			"storage: 非法存储模式 %q（合法值只有 %q / %q）—— 拒绝启动，避免「以为在跑 A 模式、实际跑 B 模式」的静默错配；"+
				"若确知风险要回落 full，设 LLM_GATEWAY_STORAGE_MODE_FALLBACK=full",
			p.Mode, ModeFull, ModeLite)
	}
}

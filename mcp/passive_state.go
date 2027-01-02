package mcp

// passive_state.go — 被动（数据面 tools/call）上游交互的归类结果（2027-W01 R3）。
//
// 「错误归类贯通被动面」：
//   - 主动探测由管理员显式触发（POST /adapters/{name}/health-check），结果
//     写 AdapterProbeState（可持久化、含 error_kind）；
//   - 被动面是数据面真实调用 tools/call 的上游结果。本文件把它也归一成同一
//     结构（PassiveProbeState）并保留在 Gateway 内存里，/health 的适配器条目
//     用 `last_passive_call` 暴露（ok / status_code / latency_ms / error_kind /
//     checked_at / age_seconds / stale），与 last_probe 同形；
//     ★ 不输出 error 文本（被动错误来自某个租户的具体调用，共享适配器的
//     状态全租户共用；全文只留在有 scope 约束的审计 Detail 里）；
//   - 被动状态**不落盘**（进程重启即清空；与熔断器同属运行期状态）。
//
// ★ 不改 healthy 判定：被动面健康仍以「启用且熔断未打开」为准（熔断阈值是
//   被动判据）；last_passive_call 只是归类证据，避免单次业务错误（如一次
//   401/404）把整个适配器在 /health 上钉成不可用。
//
// 键位：probeStateKey(adapter.TenantID, adapter.Name)。租户自有适配器按租户
// 隔离；共享适配器（TenantID 为空）全租户同一份状态，与熔断器按适配器名的
// 全局口径一致。

import "time"

// PassiveProbeState 是最近一次被动 tools/call 上游交互的归类结果。
type PassiveProbeState struct {
	OK         bool      `json:"ok"`
	StatusCode int       `json:"status_code,omitempty"`
	LatencyMs  int64     `json:"latency_ms,omitempty"`
	ErrorKind  string    `json:"error_kind,omitempty"`
	Error      string    `json:"error,omitempty"`
	CheckedAt  time.Time `json:"checked_at"`
}

// passiveStateTTL 与主动探测快照共用窗口，仅用于 /health 标注 stale。
const passiveStateTTL = probeStateTTL

// recordPassiveState 记一次被动 tools/call 结果（成功或失败）。过期条目按
// 时间摊销清理（最多每分钟全表扫一次），不在热路径上做 O(n) 扫描。
func (g *Gateway) recordPassiveState(adapterTenant, adapterName string, st PassiveProbeState) {
	if g == nil || adapterName == "" {
		return
	}
	if st.CheckedAt.IsZero() {
		st.CheckedAt = g.now()
	}
	g.passiveMu.Lock()
	if g.passiveStates == nil {
		g.passiveStates = map[string]PassiveProbeState{}
	}
	if st.CheckedAt.Sub(g.lastPassiveSweep) >= time.Minute {
		for k, v := range g.passiveStates {
			if st.CheckedAt.Sub(v.CheckedAt) > passiveStateTTL {
				delete(g.passiveStates, k)
			}
		}
		g.lastPassiveSweep = st.CheckedAt
	}
	g.passiveStates[probeStateKey(adapterTenant, adapterName)] = st
	g.passiveMu.Unlock()
}

// passiveState 读取某适配器最近的被动 tools/call 归类结果。
func (g *Gateway) passiveState(adapterTenant, adapterName string) (PassiveProbeState, bool) {
	if g == nil || adapterName == "" {
		return PassiveProbeState{}, false
	}
	g.passiveMu.Lock()
	defer g.passiveMu.Unlock()
	st, ok := g.passiveStates[probeStateKey(adapterTenant, adapterName)]
	return st, ok
}

// clearPassiveState 在适配器删除时清掉对应被动状态（避免同名重建后显示旧证据）。
func (g *Gateway) clearPassiveState(adapterTenant, adapterName string) {
	if g == nil || adapterName == "" {
		return
	}
	g.passiveMu.Lock()
	delete(g.passiveStates, probeStateKey(adapterTenant, adapterName))
	g.passiveMu.Unlock()
}

package mcp

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// AuditLog 是审计日志：内存环形缓冲 + 可选 JSONL 落盘。
//
// 环形缓冲保留最近 N 条（默认 200，与既有 tools/mcp-gateway 的审计环一致），
// 供管理端点快速查看；JSONL 落盘用于长期留存与 SIEM 导出。
type AuditLog struct {
	mu sync.RWMutex

	recordCall func(AuditEvent)
	ring       []auditEntry
	agentKey   [32]byte
	maxSize    int

	fileMu sync.Mutex
	file   *os.File
	writer *bufio.Writer
}

// Keep equality tags outside AuditEvent so callers, billing and JSONL only
// receive the masked event. Eviction removes both parts of an entry together.
type auditEntry struct {
	event    AuditEvent
	agentTag []byte
}

func (l *AuditLog) agentTag(id string) []byte {
	if id == "" {
		return nil
	}
	mac := hmac.New(sha256.New, l.agentKey[:])
	mac.Write([]byte(id))
	return mac.Sum(nil)
}

// NewAuditLog 构造审计日志。
//
// filePath 为空表示只保留内存环形缓冲（不落盘）。
func NewAuditLog(maxSize int, filePath string) (*AuditLog, error) {
	if maxSize <= 0 {
		maxSize = 200
	}
	l := &AuditLog{maxSize: maxSize}
	// Tags only need to be comparable within this in-memory window.
	rand.Read(l.agentKey[:])
	if filePath != "" {
		if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(filePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		l.file = f
		l.writer = bufio.NewWriter(f)
	}
	return l, nil
}

// SetCallRecorder receives only terminal tools/call events. Authz and
// upstream events for the same call must not be billed as additional calls.
func (l *AuditLog) SetCallRecorder(record func(AuditEvent)) {
	l.mu.Lock()
	l.recordCall = record
	l.mu.Unlock()
}

// Record 记录一条审计事件。
func (l *AuditLog) Record(ev AuditEvent) {
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	// ★ 2026-12-26（第十三轮批判式审计轮 R13-3 / R13-4）★：**写入前**统一脱敏。
	//
	//	根因：历轮修法把「上游自述自由文本」按**字段**逐个补
	//	  （R11-2 的 `Work`、R5-4 的 `Detail.error` …）
	//	  ⇒ ⇒ 而 `Tool` 与 `Detail.requested_tool` 是**另外两个**入口
	//	  ⇒ ⇒ **从没被审过** ⇒ ⇒ 明文进审计环。
	//
	//	实测 PROBE-R13-I：审批创建被拒（工具名带邮箱）
	//	  ⇒ 审计事件的 `tool` 与 `detail.requested_tool` 与
	//	    `stats.by_tool` **三处**明文。
	//	实测 PROBE-R13-M：工具名内嵌**上游自述的原始名**
	//	  ⇒ 审计事件的 `tool` 明文 ⇒ 且**随 NDJSON 落盘**
	//	  ⇒ ⇒ 已落盘的明文**不会被自动清洗**。
	//
	//	★ 为什么放在**写入前**这一个闸（而不是继续逐字段补）：
	//	  审计环是**长期留存面**（`MCP_GATEWAY_AUDIT_FILE` 会落盘）
	//	  ⇒ ⇒ **每一个**未来新增的自由文本字段都会重演同一个洞
	//	  ⇒ ⇒ 在**唯一的写入口**统一脱敏 ⇒ 新字段**默认**就是安全的
	//	  ⇒ ⇒ 这是「默认安全」而不是「默认不安全 + 逐条打补丁」。
	//
	//	★ 口径：
	//	  · `Tool` ⇒ 过脱敏器（工具名内嵌上游自述的原始名 ⇒ 是自由文本）
	//	  · `Detail` 的**字符串值** ⇒ 过脱敏器（`requested_tool` 是用户自填）
	//	  · `Detail` 的**键名**与**非字符串值**（计数、布尔）⇒ **原样**
	//	    （结构化治理元数据 ⇒ 遮了破坏统计口径）
	//	  · 其余字段（`Adapter` / `Capability` / `Sensitivity` / `Reason` …）
	//	    ⇒ **不动**（结构化治理元数据 / 原因码）
	tag := l.agentTag(ev.AgentID)
	ev = maskAuditEventFreeText(ev)
	l.mu.Lock()
	l.ring = append(l.ring, auditEntry{event: ev, agentTag: tag})
	if len(l.ring) > l.maxSize {
		l.ring = l.ring[len(l.ring)-l.maxSize:]
	}
	record := l.recordCall
	l.mu.Unlock()
	if record != nil && ev.Kind == AuditKindCall && ev.Method == "tools/call" {
		record(ev)
	}

	l.fileMu.Lock()
	defer l.fileMu.Unlock()
	if l.writer == nil {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_, _ = l.writer.Write(raw)
	_ = l.writer.WriteByte('\n')
	// 审计落盘是 best-effort：写失败不打断数据面（与仓内 shadow-write 语义一致）。
	_ = l.writer.Flush()
}

// Recent 返回最近 n 条事件（按时间倒序）。
func (l *AuditLog) Recent(n int) []AuditEvent {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if n <= 0 || n > len(l.ring) {
		n = len(l.ring)
	}
	out := make([]AuditEvent, 0, n)
	for i := len(l.ring) - 1; i >= len(l.ring)-n; i-- {
		out = append(out, l.ring[i].event)
	}
	return out
}

// Query 按条件过滤审计事件，按时间倒序。
func (l *AuditLog) Query(filter AuditFilter) []AuditEvent {
	l.mu.RLock()
	defer l.mu.RUnlock()
	tag := l.agentTag(filter.AgentID)
	out := make([]AuditEvent, 0, len(l.ring))
	for i := len(l.ring) - 1; i >= 0; i-- {
		entry := l.ring[i]
		// A literal display value still selects its group. Never mask a raw
		// query into that group: compare it with the pre-redaction tag instead.
		if filter.AgentID != "" && entry.event.AgentID != filter.AgentID && !hmac.Equal(entry.agentTag, tag) {
			continue
		}
		ev := entry.event
		if !matchesAuditFilter(ev, filter) {
			continue
		}
		out = append(out, ev)
		if filter.Limit > 0 && len(out) >= filter.Limit {
			break
		}
	}
	return out
}

func matchesAuditFilter(ev AuditEvent, filter AuditFilter) bool {
	// ★ 2026-12-26（第十五轮批判式审计轮 R15-2）★：**过滤值与事件值
	//   必须走**同一个**脱敏口径** ⇒ ⇒ 否则过滤面静默恒零命中。
	//
	//	根因：R14-2 / R14-5 把**事件**里的自由文本维度位遮了
	//	  ⇒ ⇒ 而 `matchesAuditFilter` 拿**原值**去比**已遮**的事件值
	//	  ⇒ ⇒ 按 `user_id` / `org_id` / `application_code` 等过滤
	//	    ⇒ ⇒ **恒零命中** ⇒ ⇒ 审计查询面**静默失效**
	//	  ⇒ ⇒ 实测 PROBE-R15-I：`by_user` 查询恒 0 条
	//	  ⇒ ⇒ 实测 PROBE-R15-P：`GET /mcp/control/audit?user_id=<原值>`
	//	    ⇒ ⇒ `events: []`（HTTP 200 ⇒ 看着像「没事件」而不是「查不到」）。
	//
	//	修法：**过滤值也过同一个脱敏器** ⇒ ⇒
	//	  · 按**原值**过滤 ⇒ 脱敏后与事件值**同形** ⇒ ⇒ **命中** ✔
	//	  · 按**脱敏后**的值过滤 ⇒ 脱敏器对占位符**幂等**
	//	    （`[REDACTED_EMAIL]` 等占位符不含 PII 形状 ⇒ 逐字节原样）
	//	    ⇒ ⇒ **也命中** ✔
	//	  ⇒ ⇒ 两种过滤口径**都可用** ⇒ ⇒ 查询面恢复可用。
	//
	//	★ ★ 为什么**不回显**过滤值 ★：
	//	  过滤值**只用于比较** ⇒ ⇒ 响应里只有**已遮**的事件
	//	  ⇒ ⇒ 本条**不引入**任何新的明文回出面
	//	  ⇒ ⇒ 与 R14-2 的取舍**同族**（不泄漏 vs 可按原值检索）。
	//
	//	★ ★ 口径清单（与「事件侧被遮的位」**逐一对应** ★）：
	//	  被遮的事件位：`UserID` / `OrgID`（＋ `Department` 别名）/
	//	    `Team` / `ApplicationCode` / `ClientProfile` /
	//	    `WorkloadID` / `Tool`（R13-3）/ `Work`（R11-2 填值处）
	//	  ⇒ ⇒ 这些位对应的**过滤值**一并遮。
	//	  **不遮**的位：`TenantID` / `KeyID` / `Adapter` / `Kind` /
	//	    `Outcome` / `Sensitivity`
	//
	//	★ 2026-12-27 订正（第十七轮 R17-2）★：`Capability` **已经**
	//	  被移到「被遮」那一侧（第十六轮 R16-3 把能力域收进封闭词表
	//	  ⇒ ⇒ 事件侧 `maskAuditEventFreeText` 也遮了它）
	//	  ⇒ ⇒ 而**过滤侧**当时漏了 ⇒ ⇒ 唯一「事件侧被遮、过滤侧未遮」
	//	  的维度位 ⇒ ⇒ 按**原值**过滤**恒零命中**、按**脱敏值**过滤
	//	  也命中不了（事件值是「cap [REDACTED_EMAIL]」、过滤值是
	//	  「[REDACTED_EMAIL]」⇒ ⇒ 前后缀不同 ⇒ ⇒ 也不命中）
	//	  ⇒ ⇒ 实测 PROBE-R17-B：按原值过滤 count=0。
	//	  ⇒ ⇒ 修法＝过滤侧**同口径**过脱敏器（与其它被遮位一致）。
	//	  ⇒ ⇒ **合法能力域逐字节原样**（`memory` / `code` 等脱敏器
	//	  认不出 ⇒ 原样）⇒ ⇒ 分析面「按能力域分面」口径零变化。
	//	  ⇒ ⇒ 结构化治理元数据 ⇒ 遮了破坏筛选口径。
	//
	// AgentID 在 Query 内用环内标签精确匹配，其他脱敏维度仍可能同组命中。
	if filter.TenantID != "" && ev.TenantID != filter.TenantID ||
		filter.UserID != "" && ev.UserID != maskAuditFreeText(filter.UserID) ||
		filter.OrgID != "" && ev.OrgID != maskAuditFreeText(filter.OrgID) ||
		filter.Department != "" && ev.OrgID != maskAuditFreeText(filter.Department) ||
		filter.KeyID != "" && ev.KeyID != filter.KeyID ||
		filter.Tool != "" && ev.Tool != maskAuditFreeText(filter.Tool) ||
		filter.Adapter != "" && ev.Adapter != filter.Adapter ||
		filter.Kind != "" && ev.Kind != filter.Kind ||
		filter.Outcome != "" && ev.Outcome != filter.Outcome ||
		filter.ApplicationCode != "" && ev.ApplicationCode != maskAuditFreeText(filter.ApplicationCode) ||
		filter.ClientProfile != "" && ev.ClientProfile != maskAuditFreeText(filter.ClientProfile) ||
		filter.WorkloadID != "" && ev.WorkloadID != maskAuditFreeText(filter.WorkloadID) ||
		filter.Team != "" && ev.Team != maskAuditFreeText(filter.Team) ||
		filter.Capability != "" && ev.Capability != maskAuditFreeText(filter.Capability) ||
		filter.Work != "" && ev.Work != maskAuditFreeText(filter.Work) ||
		filter.Sensitivity != "" && ev.Sensitivity != filter.Sensitivity {
		return false
	}
	if !filter.Since.IsZero() && ev.At.Before(filter.Since) {
		return false
	}
	if !filter.Until.IsZero() && ev.At.After(filter.Until) {
		return false
	}
	if !filter.Before.IsZero() && !ev.At.Before(filter.Before) {
		return false
	}
	return true
}

// AuditFilter 是审计查询条件。
type AuditFilter struct {
	AgentID         string
	TenantID        string
	UserID          string
	OrgID           string
	Department      string
	KeyID           string
	Tool            string
	Adapter         string
	Kind            string
	Outcome         string
	ApplicationCode string
	ClientProfile   string
	WorkloadID      string
	Team            string
	Capability      string
	Work            string
	Sensitivity     Sensitivity
	Since           time.Time
	Until           time.Time
	Before          time.Time
	Limit           int
}

// ExportJSONL 导出审计为 JSONL（SIEM 兼容），返回导出条数与字节数。
//
// 导出内容只含审计字段本身，不含任何凭据明文。
func (l *AuditLog) ExportJSONL(w *bufio.Writer) (int, error) {
	return l.ExportFilteredJSONL(w, AuditFilter{})
}

// ExportFilteredJSONL exports only the authorized slice of the audit log.
func (l *AuditLog) ExportFilteredJSONL(w *bufio.Writer, filter AuditFilter) (int, error) {
	events := l.Query(filter)
	count := 0
	for _, ev := range events {
		raw, err := json.Marshal(ev)
		if err != nil {
			return count, err
		}
		if _, err := w.Write(raw); err != nil {
			return count, err
		}
		if err := w.WriteByte('\n'); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// Stats 返回审计概览（按结果与类别计数）。
func (l *AuditLog) Stats() map[string]any {
	return l.FilteredStats(AuditFilter{})
}

// FilteredStats keeps aggregate counts within the same boundary as event rows.
func (l *AuditLog) FilteredStats(filter AuditFilter) map[string]any {
	filter.Limit = 0
	events := l.Query(filter)
	byOutcome := map[string]int{}
	byKind := map[string]int{}
	tools := map[string]int{}
	for _, ev := range events {
		byOutcome[ev.Outcome]++
		byKind[ev.Kind]++
		if ev.Tool != "" {
			tools[ev.Tool]++
		}
	}
	return map[string]any{
		"total":      len(events),
		"by_outcome": byOutcome,
		"by_kind":    byKind,
		"by_tool":    tools,
	}
}

// Close 关闭落盘句柄。
func (l *AuditLog) Close() error {
	l.fileMu.Lock()
	defer l.fileMu.Unlock()
	if l.writer != nil {
		_ = l.writer.Flush()
	}
	if l.file != nil {
		return l.file.Close()
	}
	return nil
}

// SortedCounts 返回按计数倒序的字典视图（面板用，避免 JSON key 无序）。
func SortedCounts(m map[string]int) []struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
} {
	out := make([]struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}, 0, len(m))
	for k, v := range m {
		out = append(out, struct {
			Name  string `json:"name"`
			Count int    `json:"count"`
		}{Name: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out
}

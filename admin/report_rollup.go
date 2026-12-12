package admin

// report_rollup.go —— 对账报表管理端读面 + Excel 导出 + 手动重跑
//（2026-09-25 对账报表落地轮；2026-09-29 多维筛选轮重写读面）。
//
// 端点（全部 superAdmin——对帐数据含全租户内部计费，不随租户角色放行）：
//
//	GET  /api/admin/report-rollup/summary
//	     ?start&end&view[&detail]
//	     [&provider_id&credential_id&api_key_id&tenant_id&person&model]
//	     区间多维 JSON：总计 + 按天 + 按天×模型（图表）+ 六个维度各自的
//	     汇总；detail=daily 追加「按天 × 维度」明细行。
//	     数据只来自 report_snapshots 的最细粒度（grain）快照，不回扫
//	     usage_facts；六个维度可任意组合过滤，总计恒等于各分组之和。
//	GET  /api/admin/report-rollup/dimensions?start&end&view
//	     筛选栏候选（各维度在区间内实际出现过的取值 + 请求数），不受当前
//	     筛选影响——否则选中一个供应商后其它供应商会从下拉里消失。
//	GET  /api/admin/report-rollup/export?同上 → xlsx 四 sheet
//	     （汇总 / 按天 / 按天×模型 / 按天明细长表），永远取明细口径。
//	POST /api/admin/report-rollup/run {"date":"YYYY-MM-DD"} → 手动重跑单日聚合
//
// 快照缺失语义：区间内当日无快照行 = worker 未跑或当日无流量，summary 以
// snapshot_dates 透出覆盖日期，不视为错误（与 stats 的 STATS_NOT_MIGRATED
// 降级同思路：表缺席时返回 degraded 而非 500）。

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kaixuan/llm-gateway-go/domains/reportrollup"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// readNoJIT 在一个**事务**里跑对帐读面，并事务级关掉 PG 的 JIT。
//
// 为什么必须关：grain 聚合是「约 20 个聚合表达式 × 10 个分组集 × 2 个
// 分支」，表达式数量极大而实际运行极短，正是 PG JIT 启发式判断失手的
// 形状——规划器把 jsonb 展开估成 85 万行（实测只有 1327 行），总成本被
// 推到 521945，越过 jit_optimize_above_cost（500000）默认阈值，PG 于是
// 花约 600ms 去编译一条实际 21ms 就能跑完的查询。
//
// 真库 A/B（2026-09-30，llm_gateway，7 天 / daily_grain）：
//
//	jit=on  629ms      jit=off 21ms
//
// 换到有真实统计信息的 365 天 / 678k 行合成库复测，jit=off 在**每个**
// 区间都不慢于 jit=on：
//
//	区间   jit=on    jit=off
//	  7天    66ms      19ms
//	 30天   719ms     105ms
//	 90天   962ms     366ms
//	365天  1845ms    1710ms
//
// 作用域：只在这个事务里。只读事务，结束即回滚，连接归还池后 GUC 自动
// 还原——**不做**连接级 SET，避免把计费聚合等真正吃 JIT 的重查询一起关掉。
// 同时顺带拿到一个一致性快照：总计与各维度分组来自同一快照，不会出现
// 两次查询之间 worker 写入导致的 Σ分组 ≠ 总计。
// pgBeginner 是 readNoJIT 需要的最小能力（*pgxpool.Pool 与 *pgx.Conn 都满足）。
// 取接口而非 *pgxpool.Pool，是为了让门能在**一条固定的连接**上验证
// 「事务结束后 GUC 有没有被还原」——用连接池验证时池子可能恰好递回另一条
// 连接，作用域写宽了也观察不到。
type pgBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

func readNoJIT(ctx context.Context, pool pgBeginner, fn func(reportrollup.Querier) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin report read: %w", err)
	}
	// 只读路径：用 Rollback 收尾即可，语义与 Commit 等价且不写 WAL。
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SET LOCAL jit = off"); err != nil {
		return fmt.Errorf("disable jit: %w", err)
	}
	return fn(tx)
}

// SetReportRollupWorker 注入每日聚合 worker（手动重跑端点用）。
func (h *Handler) SetReportRollupWorker(w interface {
	RollupDateDetached(day time.Time) (reportrollup.RollupStats, error)
}) {
	h.reportRollupWorker = w
}

// handleReportRollup 路由分发（/api/admin/report-rollup/ 前缀）。
func (h *Handler) handleReportRollup(w http.ResponseWriter, r *http.Request) {
	// lite/无 DB 模式下 adminHandler 仍会创建（保 /api/auth/*），本组端点
	// 全部依赖 PG——按仓库约定在请求时 503，而非 nil pool panic
	//（对齐 bg/audit_trimmer.go 的显式 nil-pool 守卫先例，R65）。
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not available", nil)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/summary"):
		h.handleReportRollupSummary(w, r)
	case strings.HasSuffix(r.URL.Path, "/export"):
		h.handleReportRollupExport(w, r)
	case strings.HasSuffix(r.URL.Path, "/dimensions"):
		h.handleReportRollupDimensions(w, r)
	case strings.HasSuffix(r.URL.Path, "/run"):
		h.handleReportRollupRun(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown report-rollup resource", nil)
	}
}

// reportRange 解析区间参数（YYYY-MM-DD 闭区间，系统时区日历标签）。缺省 =
// 系统时区昨日往前 7 天（今日快照尚不存在——聚合语义是 T+1 凌晨出昨日报表）。
//
// 时区审计轮（2026-11-21）修复 F1：写入侧 worker（bg/report_rollup_worker）
// 的 day 标签早已按系统时区日切，读侧缺省还停在 UTC yesterday ⇒ +08 时区
// 每天 0-8 点「昨天」标签落后一天（缺最新一天/多含一天）。改 ParseSystemDate
// 后 BuildRangeReport 仍按字段重锚 UTC（report_date 是 DATE 列，子日时刻
// 无意义），日历标签保真、SQL 边界安全。
func reportRange(r *http.Request) (time.Time, time.Time, error) {
	yesterday := settings.SystemDayStart(time.Now()).AddDate(0, 0, -1)
	end := yesterday
	start := yesterday.AddDate(0, 0, -6)
	if raw := r.URL.Query().Get("start"); raw != "" {
		parsed, err := settings.ParseSystemDate(raw)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid start (want YYYY-MM-DD): %w", err)
		}
		start = parsed
	}
	if raw := r.URL.Query().Get("end"); raw != "" {
		parsed, err := settings.ParseSystemDate(raw)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid end (want YYYY-MM-DD): %w", err)
		}
		end = parsed
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, fmt.Errorf("end before start")
	}
	if end.Sub(start) > 366*24*time.Hour {
		return time.Time{}, time.Time{}, fmt.Errorf("range cannot exceed 366 days")
	}
	return start, end, nil
}

// reportViewFilter 解析 view 与可选维度过滤。
//
// 六个维度（供应商 / 凭据 / 模型 / 租户 / 用户 / apikey）**两个视角通用**，
// 不再按视角交叉拒绝。旧实现按视角拒绝（provider_id 只在 provider 视角、
// tenant_id 只在 internal 视角）是边缘 scope 的能力限制遗留，不是业务语义——
// 对帐人同样会问「内部流量里哪些 apikey 打到了失败率高的模型」，现在 grain
// 最细粒度快照让这个问题有了正确答案。
func reportViewFilter(r *http.Request) (reportrollup.View, reportrollup.GrainFilter, error) {
	view := reportrollup.View(strings.ToLower(strings.TrimSpace(r.URL.Query().Get("view"))))
	if view == "" {
		view = reportrollup.ViewProvider
	}
	if !view.Valid() {
		return "", reportrollup.GrainFilter{}, fmt.Errorf("view must be provider, internal, credential or key")
	}
	q := r.URL.Query()
	var filter reportrollup.GrainFilter
	for _, f := range []struct {
		param string
		dst   **int64
	}{
		{"provider_id", &filter.ProviderID},
		{"credential_id", &filter.CredentialID},
		{"api_key_id", &filter.APIKeyID},
	} {
		raw := strings.TrimSpace(q.Get(f.param))
		if raw == "" {
			continue
		}
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return "", filter, fmt.Errorf("invalid %s: %w", f.param, err)
		}
		*f.dst = &v
	}
	// 文本维度：原样透传（不做大小写折叠——租户键 / 用户名 / 模型名都是
	// 标识符而非自然语言，大小写折叠会把两个不同取值合并成一个）。
	filter.TenantID = strings.TrimSpace(q.Get("tenant_id"))
	filter.Person = strings.TrimSpace(q.Get("person"))
	filter.Model = strings.TrimSpace(q.Get("model"))
	return view, filter, nil
}

// reportDailyDetail 解析明细开关：明细模式额外返回「按天 × 维度」行
// （明细表格 + 明细导出的数据面）。缺省 false = 只要汇总。
func reportDailyDetail(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("detail"))) {
	case "1", "true", "yes", "daily":
		return true
	}
	return false
}

// reportExportDetail 解析**导出**的口径，与 reportDailyDetail 的缺省相反。
//
// 页面缺省是汇总（detail=false），导出缺省是全量（detail=true）：导出是交给
// 对账人手里的交接件，缺省给全量更安全；而页面默认落在汇总视图上，用户主动
// 点开「按天明细」才把 detail=daily 发过来，两边各自自洽。
func reportExportDetail(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("detail"))) {
	case "0", "false", "no", "summary":
		return false
	}
	return true
}

// dimensionNames 一次性拉齐三个 id 维度的展示名映射（缺表/失败均退化为
// 显示 id，不阻断报表）。
//
// api_keys 的展示名来自 key_alias（人工起的别名），为空时回落到 key_prefix。
// **不能写 name**：public.api_keys 没有 name 列，information_schema 里能查到
// 的那个 name 属于 orchestrator 下的另一张同名表——查错 schema 会以为列存在，
// 真库一跑就 42703。原写法 `SELECT id, name FROM api_keys` 恒报错，又因为
// idLabelMap 吞错误而**静默**退化成空 map，页面上 apikey 一列永远显示裸 id
// 且没有任何报错线索。
func (h *Handler) dimensionNames(ctx context.Context) reportrollup.Names {
	return reportrollup.Names{
		Providers:   h.providerNames(ctx),
		Credentials: h.idLabelMap(ctx, `SELECT id, label FROM credentials`),
		APIKeys: h.idLabelMap(ctx,
			`SELECT id, COALESCE(NULLIF(key_alias, ''), key_prefix) FROM api_keys`),
	}
}

// idLabelMap 执行一条 id→名称查询。查询失败会**记日志**再返回空 map
// （非致命，页面退化成显示 id）——但必须留痕：静默吞掉一条写错的 SQL 会让
// 整列名称恒空且没有任何线索，排查时只能靠翻代码。
func (h *Handler) idLabelMap(ctx context.Context, sqlText string, args ...any) map[int64]string {
	out := map[int64]string{}
	rows, err := h.db.Query(ctx, sqlText, args...)
	if err != nil {
		slog.Error("report rollup: load id→name map failed, falling back to raw ids",
			"error", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name *string
		if err := rows.Scan(&id, &name); err != nil {
			warnRowSkip("reportRollup.idLabelMap", err)
			continue
		}
		if name != nil && *name != "" {
			out[id] = *name
		}
	}
	// 与查询失败同语义：降级成裸 id 是允许的，但迭代中断必须留痕 ——
	// 否则「整列名称恒空」和「只有几行没名称」无法区分。
	if err := rows.Err(); err != nil {
		slog.Warn("report rollup: id→name rows iteration aborted; labels partial, raw ids shown",
			"sql", sqlText, "error", err)
	}
	return out
}

// providerNames 拉供应商 id→display_name 映射（providers 缺表不致命）。
func (h *Handler) providerNames(ctx context.Context) map[int64]string {
	names := map[int64]string{}
	rows, err := h.db.Query(ctx, `SELECT id, display_name FROM providers`)
	if err != nil {
		slog.Warn("report rollup: load provider names failed, falling back to raw ids", "error", err)
		return names
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err == nil {
			names[id] = name
		} else {
			warnRowSkip("reportRollup.providerNames", err)
		}
	}
	// 同 idLabelMap：降级可接受，痕迹不可少。
	if err := rows.Err(); err != nil {
		slog.Warn("report rollup: provider name rows iteration aborted; names partial", "error", err)
	}
	return names
}

// reportDegraded 判断错误是否属于「report_snapshots 缺表（未迁移）」降级。
func reportDegraded(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "report_snapshots")
}

func (h *Handler) handleReportRollupSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	start, end, err := reportRange(r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	view, filter, err := reportViewFilter(r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	var rep *reportrollup.GrainReport
	if err := readNoJIT(r.Context(), h.db, func(q reportrollup.Querier) error {
		var berr error
		rep, berr = reportrollup.BuildGrainReport(r.Context(), q, start, end, view, filter,
			h.dimensionNames(r.Context()), reportDailyDetail(r))
		return berr
	}); err != nil {
		if reportDegraded(err) {
			respPkg.WriteJSON(w, http.StatusOK, map[string]any{"degraded": true, "error_code": "REPORT_SNAPSHOTS_NOT_MIGRATED"})
			return
		}
		slog.Error("report rollup summary failed", "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "report summary failed", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"report": rep})
}

// handleReportRollupDimensions 返回筛选栏的候选项：区间内各维度实际出现过的
// 取值 + 各自的请求数（前端按请求数降序，默认折叠小项）。
//
// 候选**不受当前筛选条件影响**（只看日期区间与视角），否则选中一个供应商后
// 其它供应商就从候选里消失，用户没法横向切换——这是筛选栏最常见的自锁坑。
func (h *Handler) handleReportRollupDimensions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	start, end, err := reportRange(r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	view, _, err := reportViewFilter(r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	var dims *reportrollup.DimensionOptions
	if err := readNoJIT(r.Context(), h.db, func(q reportrollup.Querier) error {
		var berr error
		dims, berr = reportrollup.LoadDimensionOptions(r.Context(), q, view, start, end)
		return berr
	}); err != nil {
		if reportDegraded(err) {
			respPkg.WriteJSON(w, http.StatusOK, map[string]any{"degraded": true, "error_code": "REPORT_SNAPSHOTS_NOT_MIGRATED"})
			return
		}
		slog.Error("report rollup dimensions failed", "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "report dimensions failed", nil)
		return
	}
	// 就地补展示名（不新增往返）。
	fillReportDimensionNames(dims, h.dimensionNames(r.Context()))
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"dimensions": dims})
}

func fillReportDimensionNames(dims *reportrollup.DimensionOptions, names reportrollup.Names) {
	// 候选键是文本（同一维度里 provider/credential/apikey 都是数值 id，
	// 但模型/租户/用户是字符串，统一成 string 交给前端）；名称映射按
	// ParseInt 回查，查不到就留空由前端显示 key。
	fill := func(list []reportrollup.DimensionOption, names map[int64]string) {
		for i := range list {
			id, err := strconv.ParseInt(list[i].Key, 10, 64)
			if err != nil {
				continue
			}
			if n, ok := names[id]; ok {
				list[i].Name = n
			}
		}
	}
	fill(dims.Providers, names.Providers)
	fill(dims.Credentials, names.Credentials)
	fill(dims.APIKeys, names.APIKeys)
}

func (h *Handler) handleReportRollupExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	start, end, err := reportRange(r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	view, filter, err := reportViewFilter(r)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	// ?group= 决定「按天×X」那张 sheet 按哪个维度拆。缺省 model（保持旧行为）。
	// 传错值直接 400 而不是静默回退到模型——交接出去的口径对不上是查不出来的
	// 那种错，只有在这里喊出来。
	group, err := reportrollup.ParseGrainGroup(r.URL.Query().Get("group"))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	// 导出永远取明细口径：汇总数据是明细的前端折叠，明细可再聚合而汇总
	// 不能展开——多导一层的成本远小于对账人拿到汇总却没法下钻的代价。
	var rep *reportrollup.GrainReport
	if err := readNoJIT(r.Context(), h.db, func(q reportrollup.Querier) error {
		var berr error
		rep, berr = reportrollup.BuildGrainReport(r.Context(), q, start, end, view, filter,
			h.dimensionNames(r.Context()), true)
		return berr
	}); err != nil {
		// 与 summary 同款降级：report_snapshots 缺表（未迁移）时导出
		// 也返回 degraded JSON 而非 500（R65 对齐文件头降级语义）。
		if reportDegraded(err) {
			respPkg.WriteJSON(w, http.StatusOK, map[string]any{"degraded": true, "error_code": "REPORT_SNAPSHOTS_NOT_MIGRATED"})
			return
		}
		slog.Error("report rollup export query failed", "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "report export query failed", nil)
		return
	}
	// 导出口径：显式 detail=summary/false 时只出「汇总」一张表。**缺省 true**
	// ——早先导出恒为全量 4 张，让只带 ?group= 的老调用方保持原样，不因这次
	// 改动而变窄。之所以要显式解析：页面上的「汇总 ⇄ 按天明细」开关此前对导出
	// 完全无效（前端只在打开时才发 detail=daily，关掉就不发这个参数，后端
	// 分不清「要汇总」和「没指定」）。
	detail := reportExportDetail(r)
	writeReportRollupWorkbook(w, rep, group, detail, start, end)
}

func writeReportRollupWorkbook(w http.ResponseWriter, rep *reportrollup.GrainReport, group reportrollup.GrainGroup, detail bool, start, end time.Time) {
	xlsxBytes, err := reportrollup.BuildGrainWorkbookBytes(rep, group, detail)
	if err != nil {
		slog.Error("report rollup xlsx build failed", "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "report xlsx build failed", nil)
		return
	}
	filename := reportrollup.ExportFilename(rep.View, start, end)
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(xlsxBytes)))
	_, _ = w.Write(xlsxBytes)
}

func (h *Handler) handleReportRollupRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.reportRollupWorker == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "report rollup worker not wired", nil)
		return
	}
	var req struct {
		Date string `json:"date"`
	}
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}
	// 时区审计轮（2026-11-21）F1：缺省「昨日」与日期串解析切系统时区，
	// 与 worker 写入侧的 day 标签同刻度（+08 早晨 0-8 点 UTC yesterday
	// 会取错一天，重算出来的是前天的报表）。
	day := settings.SystemDayStart(time.Now()).AddDate(0, 0, -1)
	if req.Date != "" {
		parsed, err := settings.ParseSystemDate(req.Date)
		if err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid date (want YYYY-MM-DD)", nil)
			return
		}
		day = parsed
	}
	// 与请求生命周期解耦：客户端断开不中断聚合（聚合走自带超时的
	// detached context，2026-09-25 审计轮修正）。
	stats, err := h.reportRollupWorker.RollupDateDetached(day)
	if err != nil {
		slog.Error("report rollup manual run failed", "date", day, "error", err)
		respPkg.
			// R65：错误细节（可含 SQL/约束信息）只进日志，不透传响应体。
			WriteJSONError(w, http.StatusInternalServerError, "report rollup run failed", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"date":          day.Format("2006-01-02"),
		"rows_written":  stats.RowsWritten,
		"requests_seen": stats.RequestsSeen,
	})
}

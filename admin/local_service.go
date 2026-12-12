package admin

// local_service.go —— 本地推理服务（ollama 等）的「感知 / 注册 / 启动」端点。
//
// # 这条线补的是哪块缺口
//
// 仓库里 kind='local' 的供应商通路早就齐了（catalog 条目、admin 创建、
// discovery 上下文回填、ollama-native 协议执行器），但**没有任何一段代码
// 主动去问「本机有没有推理服务在跑」** —— 过去只能靠
// scripts/local-models/register-local-provider.sh 手工敲一条命令。
//
// ⇒ 本文件把「感知」变成网关的常驻能力：扫描 ⇒ 认出运行时 ⇒ 幂等注册 ⇒
//   触发既有的模型发现管线 ⇒ 本地模型直接进供应商、可路由。
//
// ★ **不重写既有实现**：模型清单落库仍走 modelcatalog/discovery 这条唯一通路；
//   这里只负责「认出」与「触发」。
// ★ **不新增数据库表**：provider_catalog 的 kind='local' 条目（migration 671）
//   就是目录真源；凭据走既有的占位凭据约定（label='local'）。

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/localservice"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// localServiceDB 是「本地推理服务」端点的 DB 面。
//
// ★ 与 localservice.Querier **同形**（⇒ 可直接喂给它）。
// ★ h.db 是具体类型 *pgxpool.Pool ⇒ 单测注不进 pgxmock ⇒ 按仓内既有
//
//	「窄注入面」范式（usersDB / keyCreateDB / teamPolicyDB）开这个口。
type localServiceDB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// localServiceScanTimeout 是单次扫描端点的超时（探测本身有短超时，
// 这里兜的是「端点很多」的总时长）。
const localServiceScanTimeout = 20 * time.Second

// handleLocalServicesScan —— GET /api/admin/local-services
//
// 只读：扫一遍候选端点，把「认出了什么 / 每个端点为什么没认出来」
// 连同「DB 里现有的本地供应商」一起报出来。
func (h *Handler) handleLocalServicesScan(w http.ResponseWriter, r *http.Request) {
	if h.localServiceQuerier() == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not available", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), localServiceScanTimeout)
	defer cancel()

	cat, err := h.loadLocalCatalog(ctx)
	if err != nil {
		// ★ W-4 收口：**读侧**不许直写 500（★ 读超时被记成 500 ⇒ W-4 在这一片是空的 ★）
		// ⇒ 改调统一读 helper（★ 形状不变：★ 仍是 writeError 的嵌套 {"error":{"detail":op}} ★
		// ⇒ ★ 只换状态码（★ 取消⇒499／读超时⇒503／其余⇒500 ★）★）
		writeInternalErr(w, "load local catalog failed", err)
		return
	}
	report := h.scanLocalServices(ctx, cat)
	providers := h.listLocalProviders(ctx)
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"services":  localServiceReportItems(report),
		"attempts":  report.Attempts,
		"providers": providers,
		// ★ ★★ **档位（★ 2026-12-02 第 165 轮实测 ★）**：★★
		//
		// ★ 为什么必须把它**暴露出来**：★ 宿主侧 CLI（★ `cmd/localctl` ★）自己
		//   扫（★ 那是它的独立价值：★ 容器看不见本机端口 ★）⇒ ★ 而它**没有
		//   DB 连接** ⇒ ★ 拿不到目录里的档位 ⇒ ★ ⇒ **同一 kind 的多档会被
		//   归并掉一个**（★ 实测：★ whisper.cpp 的 8081／8082 只报 8081 ★）★★
		//
		// ★ 而档位**只能来自目录**（★ 本包不猜、★ 不从端口大小推断 ★）⇒ ⇒ ★
		// **⇒ 由网关把这份真源带给 CLI** ⇒ ★⇒ ★ **⇒ 两边用同一把尺子**
		// ★⇒ ★⇒ ★ **⇒ 而 CLI 侧只需一次 HTTP 调用、★ 不必自己连库** ★★
		"tiers": localServiceTiers(cat),
	})
}

// localServiceTiers 把目录里的档位整理成可 JSON 化的形态。
//
// ★ 键＝hosting_type（＝探测结果里的 kind ★）、★ 值＝该 kind 登记过的端口列表。
// ★ 空目录 ⇒ 返回空 map（★ 而**不是** nil ⇒ ★ JSON 序列化成 `{}` 而不是 `null` ★）。
func localServiceTiers(cat *localservice.Catalog) map[string][]int {
	out := map[string][]int{}
	if cat == nil {
		return out
	}
	for kind, ports := range cat.Tiers() {
		if kind == "" || len(ports) == 0 {
			continue
		}
		out[kind] = append([]int(nil), ports...)
	}
	return out
}

// handleLocalServicesRegister —— POST /api/admin/local-services/register
//
// 扫 ⇒ 把认出来的服务幂等注册成供应商 ⇒ 触发模型发现。
func (h *Handler) handleLocalServicesRegister(w http.ResponseWriter, r *http.Request) {
	if h.localServiceQuerier() == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not available", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	cat, err := h.loadLocalCatalog(ctx)
	if err != nil {
		// ★ 同上：**读侧**（★ 读 provider_catalog ★）⇒ 走统一读 helper ★
		writeInternalErr(w, "load local catalog failed", err)
		return
	}
	report := h.scanLocalServices(ctx, cat)
	results, err := h.registerLocalServices(ctx, cat, report.Services)
	if err != nil {
		// ★ **写侧**（★ upsert providers／credentials ★）⇒ ★ 走**写** helper ★
		// ⇒ ★ 写超时**不承诺可重试**（★ 503 会诱导重复写 ★）⇒ ★ 落 500 ★
		writeInternalWriteErr(w, "register local services failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"registered": results,
		"services":   localServiceReportItems(report),
	})
}

// handleLocalServicesStart —— POST /api/admin/local-services/start
//
// 拉起一个本地推理运行时并等它就绪。
//
// ★ 只有「可机器化启动」的运行时能这么起（目前是 ollama）；其余的
//
//	（vLLM / llama.cpp / LM Studio）依赖具体模型路径或 GUI ⇒ 明确报错，
//	并把 catalog 的 start_hint 回给操作者（**不假装能自动起**）。
func (h *Handler) handleLocalServicesStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"`
		Port int    `json:"port"`
		Host string `json:"host"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	kind := strings.TrimSpace(strings.ToLower(req.Kind))
	if kind == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "kind required (e.g. ollama)", nil)
		return
	}
	rt, ok := localservice.RuntimeByKind(kind)
	if !ok {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "unknown local runtime kind: "+kind, nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	res, err := localservice.Start(ctx, rt, h.localServiceStartOptions(req.Host, req.Port))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"runtime":         rt.Kind,
		"started":         res.Started,
		"already_running": res.AlreadyRunning,
		"ready":           res.Ready,
		"pid":             res.PID,
		"log":             res.LogPath,
		"root_url":        res.RootURL,
		"version":         res.Version,
	})
}

// localServiceStartOptions 组「启动」的参数。
//
// ★ **与扫描那套主机口径保持一致**（★ 同一把尺子 ★）：★ 扫描用
// `local_service.hosts` 设置 ＋ 默认候选（★ 容器内含 host.docker.internal ★）⇒
// ★ 启动也用同一套 ⇒ ★★ 否则会出现「扫描认得出它、★ 启动却说它没在跑」★★
//
//	—— 两句话互相打架、★ 而事实只有一句 ★★
//
// ★ 显式给了 host ⇒ **只探那一个**（★ 沿扫描器「显式即排他」那条口径 ★）。
func (h *Handler) localServiceStartOptions(host string, port int) localservice.StartOptions {
	opts := localservice.StartOptions{Host: strings.TrimSpace(host), Port: port}
	if opts.Host != "" {
		return opts
	}
	if hosts := strings.TrimSpace(settings.GetPlatformString("local_service.hosts", "")); hosts != "" {
		for _, one := range strings.Split(hosts, ",") {
			if one = strings.TrimSpace(one); one != "" {
				opts.Hosts = append(opts.Hosts, one)
			}
		}
	}
	return opts
}

// loadLocalCatalog 读本地目录快照（provider_catalog 的 kind='local' 条目）。
func (h *Handler) loadLocalCatalog(ctx context.Context) (*localservice.Catalog, error) {
	return localservice.LoadCatalog(ctx, h.localServiceQuerier())
}

// scanLocalServices 跑一次扫描（候选主机取自 settings，端口取自 DB 目录）。
func (h *Handler) scanLocalServices(ctx context.Context, cat *localservice.Catalog) localservice.ScanReport {
	opts := localservice.Options{}
	if hosts := strings.TrimSpace(settings.GetPlatformString("local_service.hosts", "")); hosts != "" {
		for _, host := range strings.Split(hosts, ",") {
			if host = strings.TrimSpace(host); host != "" {
				opts.Hosts = append(opts.Hosts, host)
			}
		}
	}
	// 端口取自 provider_catalog（DB 真源）⇒ 目录里新增一个本地运行时，
	// 扫描端口自动跟上，不需要改 Go 代码。
	if cat != nil {
		opts.Ports = cat.Ports()
		// ★ 档位（★ 同一 kind 的多档端口 ★）⇒ ★ 扫描结果按档位归并 ⇒
		// ★ **多档本地服务不会被合并掉**（★ whisper.cpp 的 8081／8082 ★）
		opts.Tiers = cat.Tiers()
	}
	// 单测注入面：假扫描器 ⇒ handler 编排逻辑可被钉住（不依赖本机跑着 ollama）。
	if h.localServiceScan != nil {
		return h.localServiceScan(ctx, opts.Hosts, opts.Ports)
	}
	scanner := localservice.NewScanner(opts)
	report := scanner.Scan(ctx)
	slog.Info("admin: local services scanned",
		"services", len(report.Services),
		"attempts", len(report.Attempts))
	return report
}

// registerLocalServices 把扫到的服务注册成供应商（幂等）。
func (h *Handler) registerLocalServices(ctx context.Context, cat *localservice.Catalog, services []localservice.Service) ([]map[string]any, error) {
	db := h.localServiceQuerier()
	reg := &localservice.Registrar{
		DB:      db,
		Catalog: cat,
		Encrypt: h.encryptCred,
	}
	if h.discSvc != nil {
		reg.Trigger = func(ctx context.Context, providerID int) error {
			return h.discSvc.RunOnce(ctx, providerID)
		}
	}
	out := make([]map[string]any, 0, len(services))
	for _, svc := range services {
		res, err := reg.Register(ctx, svc)
		if err != nil {
			slog.Warn("admin: register local service failed", "kind", svc.Kind, "error", err)
			out = append(out, map[string]any{
				"kind":  svc.Kind,
				"error": err.Error(),
			})
			continue
		}
		item := map[string]any{
			"kind":             svc.Kind,
			"root_url":         svc.RootURL,
			"base_url":         svc.BaseURL,
			"models":           len(svc.Models),
			"provider_id":      res.ProviderID,
			"credential_id":    res.CredentialID,
			"created":          res.Created,
			"base_url_changed": res.BaseURLChanged,
		}
		if res.Skipped != "" {
			item["skipped"] = res.Skipped
		}
		out = append(out, item)
		slog.Info("admin: local service registered",
			"kind", svc.Kind, "provider_id", res.ProviderID,
			"created", res.Created, "changed", res.BaseURLChanged, "skipped", res.Skipped)
	}
	return out, nil
}

// listLocalProviders 读 DB 里现有的本地供应商（报告用）。
func (h *Handler) listLocalProviders(ctx context.Context) []map[string]any {
	rows, err := h.localServiceQuerier().Query(ctx, `
		SELECT id, code, COALESCE(base_url, ''), enabled, manual_disabled, (deleted_at IS NOT NULL)
		FROM providers
		WHERE tenant_id = 'default' AND kind = 'local'
		ORDER BY id
	`)
	if err != nil {
		slog.Warn("admin: list local providers failed", "error", err)
		return []map[string]any{}
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int
		var code, baseURL string
		var enabled, manualDisabled, deleted bool
		if err := rows.Scan(&id, &code, &baseURL, &enabled, &manualDisabled, &deleted); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id":              id,
			"code":            code,
			"base_url":        baseURL,
			"enabled":         enabled,
			"manual_disabled": manualDisabled,
			"deleted":         deleted,
		})
	}
	// ★ ★★ **补 rows.Err() 检查**（★ 2026-12-02 审计轮真缺陷 ★★）：
	//   `for rows.Next()` 正常跑完 **不代表没有出错** ⇒ 迭代中途的 DB 错误
	//   （连接断了/服务端报错）会让 Next() 直接返回 false ⇒ ⇒ ★ 列表被**静默截断**
	//   ⇒ ⇒ ★ 而端点仍回 **200 OK** + 一个**残缺的** providers 数组
	//   ⇒ ⇒ ★ 运维看到的是「就这几个本地供应商」，而真源其实更多 ★
	//   ⇒ ★★ 故：循环后**必须**查 rows.Err() ★★
	//   （同款纪律：localservice/register.go:117 的 LoadCatalog 就是这么写的）
	if err := rows.Err(); err != nil {
		slog.Warn("admin: list local providers iteration failed", "error", err)
	}
	return out
}

// localServiceReportItems 把扫描结论转成 JSON 友好的形态。
func localServiceReportItems(report localservice.ScanReport) []map[string]any {
	out := make([]map[string]any, 0, len(report.Services))
	for _, svc := range report.Services {
		out = append(out, map[string]any{
			"kind":         svc.Kind,
			"display_name": svc.DisplayName,
			"root_url":     svc.RootURL,
			"base_url":     svc.BaseURL,
			"host":         svc.Host,
			"port":         svc.Port,
			"models":       svc.Models,
			"version":      svc.Version,
		})
	}
	return out
}

// localServiceQuerier 返回本地服务端点用的 DB 面（注入面优先，nil ⇒ h.db）。
func (h *Handler) localServiceQuerier() localServiceDB {
	if h == nil {
		return nil
	}
	if h.localServiceDB != nil {
		return h.localServiceDB
	}
	// ★ ★★ **typed-nil 陷阱**（★ 2026-12-02 审计轮实锤的真缺陷 ★★）：
	//   `return h.db`（h.db 是 *pgxpool.Pool）⇒ ★ h.db == nil 时返回的是
	//   「**装着 nil 指针的非 nil 接口**」⇒ ⇒ ★ 调用方的 `querier == nil` 判据
	//   **恒为 false** ⇒ ⇒ ★ 那道「数据库不可用 ⇒ 503」的守卫**是死代码**
	//   ⇒ ⇒ ★ 处理器继续往下走 ⇒ localservice.LoadCatalog(ctx, h.db)
	//   ⇒ ⇒ pgxpool.(*Pool).Query → Acquire → **解引用 nil 接收者 ⇒ panic** ★
	//   （cmd/gateway/main.go 在 DB 不可达时确实把 adminDB 置 nil ⇒ 该形态可达）
	//   ⇒ ★★ 故：这里**显式判 h.db == nil ⇒ 返回真正的 nil 接口** ★★
	if h.db == nil {
		return nil
	}
	return h.db
}

// SetLocalServiceDB 注入本地服务端点的 DB 面（单测用 pgxmock）。
func (h *Handler) SetLocalServiceDB(db localServiceDB) {
	h.localServiceDB = db
}

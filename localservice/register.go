package localservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kaixuan/llm-gateway-go/provider"
	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
)

// localPlaceholderSecret 是本地供应商凭据的占位密钥明文。
//
// ★ 取自 provider/catalog（admin 与 provider 两面的解密缝共用同一份值）——
//
//	不在本包另立一份常量（同一把尺子只一份实现）。
const localPlaceholderSecret = providercatalog.LocalNoKeyPlaceholder

// Querier 是本包用到的最小 DB 接口（*pgxpool.Pool 与 pgx.Tx 都满足）。
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// CatalogEntry 是 provider_catalog 里 kind='local' 的一行（注册要用到的字段）。
//
// ★ 真源是 DB：code / protocol / 默认端口 / 启动提示词都在这里。
//
//	本包的 Go 侧只提供**指纹**与**无 DB 时的兜底**。
type CatalogEntry struct {
	// Code 是供应商 code（= 注册后 providers.code）。
	Code string
	// DisplayName 是面向人的名字。
	DisplayName string
	// Protocol 是协议（openai-completions 等）。
	Protocol string
	// HostingType 是运行时种类（= capabilities.hosting_type）——**与探测结果对接的键**。
	HostingType string
	// DefaultPort 是 capabilities.default_port。
	DefaultPort int
	// StartHint 是 capabilities.start_hint（人读）。
	StartHint string
	// ModelsEndpointTemplate 是 models_endpoint_template（空 ⇒ 不是模型服务）。
	ModelsEndpointTemplate string
}

// Capabilities 是 `provider_catalog.capabilities` 的结构化形态。
//
// ★ 一份实现（★ `ParseCapabilities` ★）⇒ ★ 目录加载（★ `LoadCatalog` ★）与
// admin 建本地供应商（★ `admin/providers.go` ★）读 `default_port` 的口径
// **不会分叉** ★
type Capabilities struct {
	// HostingType 是运行时种类（★ 与探测结果对接的键 ★）。
	HostingType string `json:"hosting_type"`
	// DefaultPort 是该本地类型的默认端口。
	DefaultPort int `json:"default_port"`
	// StartHint 是人读的启动提示。
	StartHint string `json:"start_hint"`
}

// ParseCapabilities 解析 `provider_catalog.capabilities` 的 JSON 文本。
//
// ★ 解析失败 ⇒ 返回**零值**（★ 不 panic、★ 不猜 ★）⇒ ★ 调用方据此拒绝而不是写入
// 一个来路不明的地址 ★
func ParseCapabilities(raw string) Capabilities {
	var c Capabilities
	if strings.TrimSpace(raw) == "" {
		return c
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return Capabilities{}
	}
	c.HostingType = strings.TrimSpace(strings.ToLower(c.HostingType))
	return c
}

// Catalog 是本地目录的一个快照。
type Catalog struct {
	entries       []CatalogEntry
	byHostingType map[string]CatalogEntry
	byCode        map[string]CatalogEntry
}

// LoadCatalog 读出 kind='local' 的目录条目。
//
// ★ 只取**有 models_endpoint_template** 的条目：没有模型清单端点的条目
//
//	（whisper-cpp 那种音频服务）不参与「自动感知模型」的流程。
func LoadCatalog(ctx context.Context, db Querier) (*Catalog, error) {
	if db == nil {
		return nil, errors.New("localservice: nil db")
	}
	rows, err := db.Query(ctx, `
		SELECT code,
		       COALESCE(display_name, ''),
		       COALESCE(protocol, ''),
		       COALESCE(models_endpoint_template, ''),
		       COALESCE(capabilities::text, '{}')
		FROM provider_catalog
		WHERE kind = 'local'
	`)
	if err != nil {
		return nil, fmt.Errorf("localservice: query local catalog: %w", err)
	}
	defer rows.Close()

	cat := &Catalog{
		byHostingType: map[string]CatalogEntry{},
		byCode:        map[string]CatalogEntry{},
	}
	for rows.Next() {
		var e CatalogEntry
		var capsRaw string
		if err := rows.Scan(&e.Code, &e.DisplayName, &e.Protocol, &e.ModelsEndpointTemplate, &capsRaw); err != nil {
			return nil, fmt.Errorf("localservice: scan local catalog: %w", err)
		}
		caps := ParseCapabilities(capsRaw)
		e.HostingType = caps.HostingType
		e.DefaultPort = caps.DefaultPort
		e.StartHint = caps.StartHint
		if e.ModelsEndpointTemplate == "" {
			continue
		}
		cat.entries = append(cat.entries, e)
		cat.byCode[e.Code] = e
		if e.HostingType != "" {
			cat.byHostingType[e.HostingType] = e
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("localservice: iterate local catalog: %w", err)
	}
	return cat, nil
}

// ByKind 按运行时种类取目录条目（认不出来 ⇒ false）。
func (c *Catalog) ByKind(kind string) (CatalogEntry, bool) {
	if c == nil {
		return CatalogEntry{}, false
	}
	e, ok := c.byHostingType[strings.TrimSpace(strings.ToLower(kind))]
	return e, ok
}

// ByCode 按供应商 code 取目录条目。
func (c *Catalog) ByCode(code string) (CatalogEntry, bool) {
	if c == nil {
		return CatalogEntry{}, false
	}
	e, ok := c.byCode[strings.TrimSpace(strings.ToLower(code))]
	return e, ok
}

// Entries 返回全部条目（副本）。
func (c *Catalog) Entries() []CatalogEntry {
	if c == nil {
		return nil
	}
	out := make([]CatalogEntry, len(c.entries))
	copy(out, c.entries)
	return out
}

// Ports 返回目录里登记的本地端口（升序、去重）——扫描候选端口的**真源**。
func (c *Catalog) Ports() []int {
	if c == nil {
		return nil
	}
	seen := map[int]bool{}
	var out []int
	for _, e := range c.entries {
		if e.DefaultPort <= 0 || seen[e.DefaultPort] {
			continue
		}
		seen[e.DefaultPort] = true
		out = append(out, e.DefaultPort)
	}
	sort.Ints(out)
	return out
}

// RegisterResult 是一次注册的结果。
type RegisterResult struct {
	// ProviderID 是供应商 id（被跳过时为 0）。
	ProviderID int
	// CredentialID 是占位凭据 id。
	CredentialID int64
	// Created 表示这次**新建**了供应商（false ⇒ 已存在）。
	Created bool
	// BaseURLChanged 表示 base_url 发生了变化（修了旧配置漂移）。
	BaseURLChanged bool
	// Skipped 是跳过原因（被跳过时非空）。
	Skipped string
}

// Registrar 把认出来的本地服务幂等地写成供应商 + 占位凭据。
type Registrar struct {
	// DB 是写入目标。
	DB Querier
	// Catalog 是本地目录快照（注册时按 hosting_type 对接）。
	Catalog *Catalog
	// Encrypt 是凭据加密函数（nil ⇒ 落明文占位值）。
	//
	// ★ 明文占位值（provider/catalog.LocalNoKeyPlaceholder）是**被容忍**的：
	//   admin 与 provider 两面的解密缝都对「精确等于该常量」的明文直通。
	//   传 Encrypt 时走真加密（与既有播种路径同款）。
	Encrypt func([]byte) (string, error)
	// Trigger 在注册成功后触发模型发现（可为 nil）。
	//
	// ★ 模型清单的落库**不在本包做** ⇒ 这里只触发既有的
	//   discovery.Service.RunOnce / admin refresh-models 管线。
	Trigger func(ctx context.Context, providerID int) error
}

// Register 把一个被认出来的服务注册成供应商。
//
// ★ 幂等：同 code 重复调用不会产生第二行供应商/凭据；
//
//	base_url 漂移会被修正（这正是历史 seed 留下的 `{host}:{port}` 残留的修法）。
func (r *Registrar) Register(ctx context.Context, svc Service) (RegisterResult, error) {
	var res RegisterResult
	if r == nil || r.DB == nil {
		return res, errors.New("localservice: registrar has no db")
	}
	if svc.Kind == "" {
		res.Skipped = "unknown runtime kind"
		return res, nil
	}
	entry, ok := r.Catalog.ByKind(svc.Kind)
	if !ok {
		res.Skipped = fmt.Sprintf("no local provider_catalog entry for hosting_type %q", svc.Kind)
		return res, nil
	}
	baseURL := svc.BaseURL
	if baseURL == "" {
		baseURL = svc.RootURL + "/v1"
	}
	// ★ 本地供应商的 base_url 必须指向回环/私网（admin 侧同款规则，
	//   这里是**同一份实现**——避免两把尺子漂移）。
	if msg := ValidateLocalBaseURL(baseURL); msg != "" {
		res.Skipped = msg
		return res, nil
	}

	providerID, created, changed, err := r.upsertProvider(ctx, entry, baseURL)
	if err != nil {
		return res, err
	}
	res.ProviderID = providerID
	res.Created = created
	res.BaseURLChanged = changed

	credID, err := r.ensureCredential(ctx, providerID)
	if err != nil {
		return res, err
	}
	res.CredentialID = credID

	if r.Trigger != nil && providerID > 0 {
		if err := r.Trigger(ctx, providerID); err != nil {
			// ★ 触发失败**不回滚注册**：供应商与凭据已经就位，
			//   下一次发现周期自己会补上模型清单。
			return res, fmt.Errorf("localservice: trigger discovery for provider %d: %w", providerID, err)
		}
	}
	return res, nil
}

// upsertProvider 幂等地写供应商行。
//
// ★ 语义分三档（结果里分别用 Created / BaseURLChanged 表达）：
//
//	① 行不存在 ⇒ **新建**（Created=true）。
//	② 行存在但 base_url 漂了（或行已软删）⇒ **就地修正**（BaseURLChanged=true）——
//	   这正是历史 seed 留下的 `http://{host}:{port}` 模板残留的修法。
//	③ 行存在且 base_url 一致 ⇒ **不动**（幂等）。
func (r *Registrar) upsertProvider(ctx context.Context, entry CatalogEntry, baseURL string) (int, bool, bool, error) {
	display := entry.DisplayName
	if display == "" {
		display = entry.Code
	}
	protocol := entry.Protocol
	if protocol == "" {
		protocol = "openai-completions"
	}

	var existingID int
	var existingBase string
	var softDeleted bool
	err := r.DB.QueryRow(ctx, `
		SELECT id, COALESCE(base_url, ''), (deleted_at IS NOT NULL)
		FROM providers WHERE tenant_id = 'default' AND code = $1
	`, entry.Code).Scan(&existingID, &existingBase, &softDeleted)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// ① 新建。
		var id int
		err = r.DB.QueryRow(ctx, `
			INSERT INTO providers (tenant_id, code, display_name, catalog_code, is_custom, kind, category, protocol, base_url, enabled)
			VALUES ('default', $1, $2, $3, FALSE, 'local', 'self_host', $4, $5, TRUE)
			ON CONFLICT (tenant_id, code) DO NOTHING
			RETURNING id
		`, entry.Code, display, entry.Code, protocol, baseURL).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			// 并发窗口：别人刚建好 ⇒ 读既有行，本轮算「没新建」。
			id, rerr := r.providerID(ctx, entry.Code)
			if rerr != nil {
				return 0, false, false, rerr
			}
			return id, false, false, nil
		}
		if err != nil {
			return 0, false, false, fmt.Errorf("localservice: insert provider %s: %w", entry.Code, err)
		}
		// ★ 新建路径**也要对齐端点行副本**（★ 2026-12-02 审计轮真缺陷 ★）：
		//   旧实现在这里直接 return ⇒ ⇒ 新建的本地供应商**永远没有**端点行
		//   ⇒ ⇒ 「端点行副本跟随真源」这条纪律在新建路径上是**断的**
		//   ⇒ ⇒ 读端按端点行取地址时会把新供应商**读成没有地址** ★
		//   ⇒ ★★ 故：与既有行走同一个对齐动作 ★★
		r.syncLocalEndpointBaseURL(ctx, id, protocol, baseURL)
		return id, true, false, nil
	case err != nil:
		return 0, false, false, fmt.Errorf("localservice: read provider %s: %w", entry.Code, err)
	}

	// ② / ③ 既有行。
	//
	// ★ 拆成「先对齐、再判是否变更」两步：端点行副本的对齐**必须无条件做**
	//   （分叉恰恰发生在「provider 已修好、副本没修」的时刻 ⇒ 只在 base_url
	//   变化时对齐，恰好漏掉这种情况）。
	//
	// ★ ★★ **不动 manual_disabled**（★ 2026-12-02 审计轮实锤的真缺陷 ★★）：
	//   `manual_disabled` 是**运维显式的下线开关**
	//   （admin/providers.go 的 PATCH /api/admin/providers/{id}/enable 置 TRUE；
	//   cmd/gateway/main.go 的候选过滤按 `manual_disabled = FALSE` 选人）⇒
	//   而本 worker 是**自动写侧** ⇒ 仓内既有纪律是「自动写侧只置 TRUE、
	//   **从不置 FALSE**」（见 domains/credential/auto_revoke.go:27 同款纪律）。
	//   ⇒ ★ 若这里置 FALSE ⇒ **运维刚下线的本地供应商会被周期 worker 悄悄
	//   重新拉回路由候选集** ⇒ ★ 运维的开关形同虚设 ★
	//   ⇒ ★★ 故：base_url 与软删照修，**manual_disabled 一律不碰** ★★
	if existingBase != baseURL || softDeleted {
		if _, err := r.DB.Exec(ctx, `
			UPDATE providers
			SET base_url = $1, deleted_at = NULL, updated_at = NOW()
			WHERE id = $2
		`, baseURL, existingID); err != nil {
			return 0, false, false, fmt.Errorf("localservice: update provider %s: %w", entry.Code, err)
		}
	}
	r.syncLocalEndpointBaseURL(ctx, existingID, baseURL)
	if existingBase == baseURL && !softDeleted {
		return existingID, false, false, nil
	}
	return existingID, false, true, nil
}

// syncLocalEndpointBaseURL 把本地供应商的**端点行副本**对齐到 provider 的 base_url。
//
// ★ 为什么必须做（2026-12-02 第 148 轮实测）：provider_endpoint_protocols 是
//   providers.base_url 的派生副本；副本陈旧时，端点选择器会在协议匹配命中它
//   之后**直接用副本的地址发请求**（internal/endpointselect 的 stage1a/1b/1c
//   都是 `BaseURL: ep.BaseURL`）⇒ 容器里 127.0.0.1 指的是容器自己 ⇒ 本地模型
//   必然连不上。
//
// ★ ★★ 2026-12-02 12h 修订审计轮 P1-4：★ **不再传 protocol** ★★
//
//	★ 原实现把 **catalog 的 protocol**（★ entry.Protocol ★）当「端点行的协议键」
//	  传下去 ⇒ ★ 而 admin/local_provider.go 传的是 **providers 行的 protocol**
//	  ⇒ ★ **两把尺子不同源** ★
//	★ ⇒ ★ 且 catalog 的 protocol 对本地服务**恒为 openai-completions**（★ 目录表
//	  里本地一族都登记成这个 ★）⇒ ★ 一旦供应商行的 protocol 被 PATCH 改成别的
//	  （★ 含 'adaptive' ★）⇒ ★ 两边就会**指向不同的端点行** ★
//	★ ⇒ ★ 现在协议键**不由调用方给**（★ SQL 按 kind='local' 取该供应商的
//	  **全部**端点行 ★）⇒ ★ 这条分歧**结构性消失** ★
//
// ★ best-effort：对齐失败**不**让注册失败（端点行陈旧只会让路由打错地址，
//   而注册本身已经成功）—— 但必须留日志，不能静默。
func (r *Registrar) syncLocalEndpointBaseURL(ctx context.Context, providerID int, baseURL string) {
	res, err := provider.SyncLocalEndpointBaseURL(ctx, r.DB, providerID, baseURL)
	if err != nil {
		slog.Warn("localservice: sync provider endpoint base_url failed",
			"provider_id", providerID, "error", err)
		return
	}
	if res.Changed {
		slog.Info("localservice: synced provider endpoint base_url",
			"provider_id", providerID, "base_url", baseURL,
			"rows_changed", res.ChangedProtocols)
	}
}

// providerID 读供应商 id。
func (r *Registrar) providerID(ctx context.Context, code string) (int, error) {
	var id int
	err := r.DB.QueryRow(ctx, `
		SELECT id FROM providers WHERE tenant_id = 'default' AND code = $1
	`, code).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("localservice: read provider %s: %w", code, err)
	}
	return id, nil
}

// ensureCredential 幂等地建占位凭据（本地服务不校验 key）。
func (r *Registrar) ensureCredential(ctx context.Context, providerID int) (int64, error) {
	secret := localPlaceholderSecret
	if r.Encrypt != nil {
		enc, err := r.Encrypt([]byte(localPlaceholderSecret))
		if err != nil {
			return 0, fmt.Errorf("localservice: encrypt placeholder credential: %w", err)
		}
		secret = enc
	}
	var id int64
	err := r.DB.QueryRow(ctx, `
		INSERT INTO credentials (provider_id, label, secret_ciphertext, status, concurrency_limit, fp_slot_limit, balance_usd, plan_type)
		VALUES ($1, 'local', $2, 'active', 4, 4, 1000.0, 'free')
		ON CONFLICT (provider_id) WHERE label = 'local' AND status <> 'deleted'
		DO NOTHING
		RETURNING id
	`, providerID, []byte(secret)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// 已存在 ⇒ 复用（与 admin.ensureLocalCredential 同款语义）。
		err = r.DB.QueryRow(ctx, `
			SELECT id FROM credentials
			WHERE provider_id = $1 AND label = 'local' AND status <> 'deleted'
			ORDER BY id LIMIT 1
		`, providerID).Scan(&id)
	}
	if err != nil {
		return 0, fmt.Errorf("localservice: ensure credential for provider %d: %w", providerID, err)
	}
	return id, nil
}

// localPrivateCIDRs 是本地供应商 base_url 允许落内的网段。
//
// ★ 与 admin/local_provider.go 的既有规则**同款**（这里搬成一份实现，
//
//	admin 侧改为调用本包 ⇒ 同一把尺子只一份实现）。
var localPrivateCIDRs = func() []*net.IPNet {
	blocks := []string{
		"127.0.0.0/8",    // IPv4 loopback
		"10.0.0.0/8",     // RFC1918
		"172.16.0.0/12",  // RFC1918
		"192.168.0.0/16", // RFC1918
		"::1/128",        // IPv6 loopback
		"fc00::/7",       // IPv6 ULA
	}
	out := make([]*net.IPNet, 0, len(blocks))
	for _, b := range blocks {
		_, n, err := net.ParseCIDR(b)
		if err != nil {
			panic("localservice: bad CIDR literal: " + err.Error())
		}
		out = append(out, n)
	}
	return out
}()

// ValidateLocalBaseURL 确保 base_url 指向回环/私网地址。
// 返回 "" 表示合法；否则返回面向操作者的错误文案。
//
// ★ 规则与 admin 侧一致：主机名必须是**字面 IP** 且精确落在私网段内；
//
//	域名一律拒绝（防止 "10.evil.com" 这类伪私网主机名）。
//	例外：localhost 与 Docker 桌面 host.docker.internal。
func ValidateLocalBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "local provider requires base_url"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "local provider base_url is not a valid URL: " + raw
	}
	switch u.Scheme {
	case "http", "https":
	default:
		return "local provider base_url must use http(s): " + raw
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return ""
	}
	// Docker 桌面环境：网关容器经 host.docker.internal 访问宿主机本地服务。
	if host == "host.docker.internal" || strings.HasSuffix(host, ".docker.internal") || host == "host.internal.internal" {
		return ""
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "local provider base_url must point to a loopback/private host (got " + host + ")"
	}
	for _, n := range localPrivateCIDRs {
		if n.Contains(ip) {
			return ""
		}
	}
	return "local provider base_url must point to a loopback/private host (got " + host + ")"
}

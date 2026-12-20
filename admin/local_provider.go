package admin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kaixuan/llm-gateway-go/localservice"
	"github.com/kaixuan/llm-gateway-go/provider"
	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
)

// local.go — 本地托管模型供应商（kind='local'）的共享辅助逻辑。
//
// 设计契约（2026-09-07，本地模型网关接入）：
//   1. 本地供应商来自 provider_catalog 中 kind='local' 的条目。
//      code 命名有两种来源：migration 671 的短 code（ollama / mlx /
//      llamacpp / lmstudio / vllm）与 scripts/local-models/
//      register-local-provider.sh 的 local-* 前缀（local-ollama /
//      local-mlx-lm / ...）。两种都支持（见
//      defaultLocalBaseURLForCode 的归一化处理）。
//   2. 本地服务不校验 Authorization，因此凭据不需要真实 API key：
//      addCredential 对 local 供应商允许 api_key 为空，自动写入占位密钥
//      localNoKeyPlaceholder（照常走 Fernet/AES 加密存储）。
//   3. 占位密钥不可修改：rotate-primary-key / add-extra-key 对 local
//      供应商一律 400（localCredentialsImmutable）。
//   4. base_url 必须指向回环/私网地址，防止把本地托管服务误配到公网端点。

// localNoKeyPlaceholder 是本地供应商凭据的占位密钥明文。
// 加密后存入 credentials.secret_ciphertext，解密后作为 Bearer token 发给
// 本地服务 —— 本地服务不校验该值，但保持非空可以复用全部既有链路
// （discovery 解密、relay Authorization 头、probe）。
// 2026-10-26 多模态标准接口轮：常量本体提升到 provider/catalog（admin 与
// provider 两面的解密缝共用同一份值——「同一把尺子只一份实现」），此处
// 保留包内别名以最小化改动面。
const localNoKeyPlaceholder = providercatalog.LocalNoKeyPlaceholder

// LocalProviderKind 是 providers.kind / provider_catalog.kind 的本地值。
const LocalProviderKind = "local"

// normalizeLocalProviderCiphertext 把「本地供应商 + 空密文」归一化为项目
// 约定的占位密钥明文。
//
// 背景（2026-12-21 glimmer 现场）：数据面 provider/client.go 的解密缝把
// 空/NULL secret_ciphertext 视为「无 key」并返回 "" 成功（本地推理服务不
// 校验 Authorization），discovery / credential_cycler / credential_probe_v2
// 同样对 len==0 返回空串成功；唯独管理面 decryptCred 交给 secret.DecryptAny
// 后对空串返回 ErrUnknownFormat，导致会话 Ping / 健康检查对本地无 key 凭据
// 报 "decrypt credential failed"，而实际请求 200。
//
// 只在 kind='local' 时归一化：云端供应商凭据缺密文仍按解密失败 fail-closed，
// 不掩盖密钥丢失。非空密文（含损坏密文）一律原样透传，由解密链路如实报错。
func normalizeLocalProviderCiphertext(ciphertext, providerKind string) string {
	if isLocalKind(providerKind) && len(ciphertext) == 0 {
		return localNoKeyPlaceholder
	}
	return ciphertext
}

// decryptCredStrForProviderKind 是带供应商 kind 语义的解密入口：本地供应商
// 的空密文按占位密钥处理，其余完全走既有 decryptCredStr。
func (h *Handler) decryptCredStrForProviderKind(ciphertext, providerKind string) (string, error) {
	return h.decryptCredStr(normalizeLocalProviderCiphertext(ciphertext, providerKind))
}

// localCredentialRepairDB 是启动期本地凭据修复用的最小 DB 面（便于 pgxmock 钉测）。
type localCredentialRepairDB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// RepairLocalProviderEmptyCredentials 把 kind='local' 供应商下 secret_ciphertext
// 为 NULL/空的凭据回填为规范加密占位密钥（localNoKeyPlaceholder）。
//
// 为什么需要：网关自己的建凭据路径（addCredential / ensureLocalCredential /
// catalog 播种）都会把占位密钥加密后落库，但带外写入（运维脚本/批量注册直接
// 写 SQL）可能留下空密文。空密文在数据面可用，却会让管理面会话 Ping、健康检查
// 以及 modality_verification/capability_backfill（要求 v1 信封）持续失败。
// 启动期幂等修复，把它们规范化到同一形态。
//
// 只动空/NULL 密文；非空但损坏的密文（例如字面 [REDACTED:secret]）不在这里
// 覆盖——那是真值丢失，应由运营重新录入，自动覆盖会销毁排障线索。
// 返回实际修复的行数；encryptCred 为 nil 时不做任何事。
func RepairLocalProviderEmptyCredentials(ctx context.Context, db localCredentialRepairDB, encryptCred func([]byte) (string, error)) (int64, error) {
	if db == nil || encryptCred == nil {
		return 0, nil
	}
	encrypted, err := encryptCred([]byte(localNoKeyPlaceholder))
	if err != nil {
		return 0, fmt.Errorf("repair local provider credentials: encrypt placeholder: %w", err)
	}
	tag, err := db.Exec(ctx, `
		UPDATE credentials c
		SET secret_ciphertext = $1, updated_at = NOW()
		FROM providers p
		WHERE p.id = c.provider_id
		  AND p.kind = 'local'
		  AND c.status <> 'deleted'
		  AND (c.secret_ciphertext IS NULL OR octet_length(c.secret_ciphertext) = 0)
	`, []byte(encrypted))
	if err != nil {
		return 0, fmt.Errorf("repair local provider credentials: %w", err)
	}
	if rows := tag.RowsAffected(); rows > 0 {
		provider.InvalidateAllCandidateCache()
		return rows, nil
	}
	return 0, nil
}

// isLocalKind reports whether a providers.kind / catalog.kind value means a
// locally hosted inference service.
func isLocalKind(kind string) bool {
	return strings.TrimSpace(strings.ToLower(kind)) == LocalProviderKind
}

// errLocalCredentialImmutable 是对本地供应商凭据执行写操作时的拒绝文案。
const errLocalCredentialImmutable = "local provider credential is managed automatically and cannot be rotated or modified"

// localPrivateCIDRs 是本地供应商 base_url 允许落内的回环/私网网段
// （IPv4 回环 + RFC1918 + IPv6 回环/ULA）。刻意不含链路本地段
// （169.254.0.0/16、fe80::/10）——云厂商 metadata 服务（169.254.169.254）
// 是经典 SSRF 目标，不得借"本地供应商"配置放行。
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
			panic("local_provider: bad CIDR literal: " + err.Error())
		}
		out = append(out, n)
	}
	return out
}()

// isLocalPrivateIP 精确判断字面 IP 是否属于回环/私网段。
func isLocalPrivateIP(ip net.IP) bool {
	for _, n := range localPrivateCIDRs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// validateLocalBaseURL 确保本地供应商的 base_url 指向回环或私网地址。
// 返回 "" 表示合法；否则返回面向操作者的错误文案。
//
// 判定规则（2026-09-07 审计收紧）：主机名必须是字面 IP 且精确落在
// localPrivateCIDRs 网段内；域名一律拒绝（此前按 "10."/"192.168." 字符串
// 前缀匹配，"10.evil.com"、"192.168.attacker.tld" 这类伪私网主机名会被放行）。
// 保留 localhost 与 Docker 桌面 host.docker.internal 例外。
func validateLocalBaseURL(raw string) string {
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
	if ip == nil || !isLocalPrivateIP(ip) {
		return "local provider base_url must point to a loopback/private host (got " + host + ")"
	}
	return ""
}

// ensureLocalCredential 为刚创建的本地供应商自动创建占位凭据。
// 幂等：同名 label 已存在 active 凭据时直接复用（ON CONFLICT 不适用，
// credentials 无唯一约束，这里按查询判断）。
// 返回 credential id；失败不阻塞供应商创建（记日志，运营可手工补建）。
func (h *Handler) ensureLocalCredential(ctx context.Context, providerID int, displayName string) int64 {
	// 已有凭据则复用
	var existing int64
	err := h.db.QueryRow(ctx, `
		SELECT id FROM credentials
		WHERE provider_id = $1 AND status NOT IN ('deleted')
		ORDER BY id LIMIT 1
	`, providerID).Scan(&existing)
	if err == nil {
		return existing
	}

	encrypted, encErr := h.encryptCred([]byte(localNoKeyPlaceholder))
	if encErr != nil {
		slog.Error("local provider: encrypt placeholder key failed", "provider_id", providerID, "error", encErr)
		return 0
	}

	// 本地服务无计费概念：plan_type=free。balance_usd 必须给正值 ——
	// 路由器会把 balance<=0 的凭据按 "balance:zero" 过滤掉（2026-09-07
	// 端到端实测踩坑）。给与常规凭据相同的默认余额；并发限制取保守小值，
	// 避免 auto 路由把高并发流量全压到单进程本地推理服务上。
	//
	// 并发重入防护：ON CONFLICT 命中迁移 679 的局部唯一索引
	// （每 provider 至多一条活着的 local 占位凭据），输掉竞争的一方
	// 复读胜者，不再产生第二份并发额度。
	var id int64
	err = h.db.QueryRow(ctx, `
		INSERT INTO credentials (provider_id, label, secret_ciphertext, status, concurrency_limit, fp_slot_limit, balance_usd, plan_type)
		VALUES ($1, 'local', $2, 'active', 4, 4, 1000.0, 'free')
		ON CONFLICT (provider_id) WHERE label = 'local' AND status <> 'deleted'
		DO NOTHING
		RETURNING id
	`, providerID, encrypted).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// 输掉插入竞争：复用已有占位凭据。
		err = h.db.QueryRow(ctx, `
			SELECT id FROM credentials
			WHERE provider_id = $1 AND label = 'local' AND status NOT IN ('deleted')
			ORDER BY id LIMIT 1
		`, providerID).Scan(&id)
	}
	if err != nil {
		slog.Error("local provider: auto credential insert failed", "provider_id", providerID, "error", err)
		return 0
	}
	slog.Info("local provider: auto-created placeholder credential",
		"provider_id", providerID,
		"credential_id", id,
		"provider", displayName,
	)
	return id
}

// providerKindByID 读取供应商 kind（"" 表示查询失败/不存在，由调用方兜底）。
// h.db 为 nil（单测构造的裸 Handler）时安全返回 ""。
func (h *Handler) providerKindByID(ctx context.Context, providerID int) string {
	if h == nil || h.db == nil {
		return ""
	}
	var kind string
	err := h.db.QueryRow(ctx, `SELECT COALESCE(kind,'') FROM providers WHERE id = $1`, providerID).Scan(&kind)
	if err != nil {
		return ""
	}
	return kind
}

// repairLocalProvider 幂等修复已存在的本地供应商：
//  1. base_url 仍含 {host}/{port} 模板占位符（历史 seed 残留）或为空时，
//     用请求传入的渲染值（或回环默认端口规则）修复；
//  2. 无凭据时自动创建占位凭据。
//
// 返回 (provider_id, credential_id, true)。供应商不存在或 kind 不是 local
// 返回 false，调用方回落 409。
func (h *Handler) repairLocalProvider(ctx context.Context, code, renderedBaseURL string) (int, int64, bool) {
	var id int
	var kind, baseURL string
	err := h.db.QueryRow(ctx, `
		SELECT id, COALESCE(kind,''), COALESCE(base_url,'')
		FROM providers
		WHERE tenant_id = 'default' AND code = $1 AND deleted_at IS NULL
	`, code).Scan(&id, &kind, &baseURL)
	if err != nil || !isLocalKind(kind) {
		return 0, 0, false
	}

	// base_url 修复：占位符残留 → 请求值优先，其次按 code 默认端口渲染。
	if strings.Contains(baseURL, "{host}") || strings.Contains(baseURL, "{port}") || baseURL == "" {
		fixed := strings.TrimSpace(renderedBaseURL)
		if fixed == "" || strings.Contains(fixed, "{host}") {
			fixed = defaultLocalBaseURLForCode(code)
		}
		if fixed != "" {
			if _, err := h.db.Exec(ctx,
				`UPDATE providers SET base_url = $1, updated_at = NOW() WHERE id = $2`, fixed, id); err != nil {
				slog.Warn("local provider: base_url repair failed", "provider_id", id, "error", err)
			} else {
				slog.Info("local provider: repaired template base_url",
					"provider_id", id, "code", code, "base_url", fixed)
				// ★ 端点行是 base_url 的派生副本 ⇒ 一起对齐，否则端点选择器
				//   仍会拿陈旧副本的地址发请求（容器里 127.0.0.1 = 容器自己）。
				h.syncLocalProviderEndpoint(ctx, id, fixed)
			}
		}
	}

	credID := h.ensureLocalCredential(ctx, id, code)
	return id, credID, true
}

// providerWriteFace 返回供应商写路径的 DB 面（★ 窄注入面；nil ⇒ h.db ★）。
//
// ★ 2026-12-02 12h 修订审计轮 P1-3：★ 让「真源写失败必须报错」能被单测钉住 ★
// （★ 按 policyDB / usersDB 的同款范式 ★）。
func (h *Handler) providerWriteFace() providerWriteDB {
	if h.providerWriteDB != nil {
		return h.providerWriteDB
	}
	return h.db
}

// syncLocalProviderEndpoint 把本地供应商的**端点行副本**对齐到它的 base_url。
//
// ★ 判据在 provider.SyncLocalEndpointBaseURL 的 SQL 里（kind='local'）⇒
//
//	这里不必自己判 kind；非本地供应商调用它是无操作。
//
// ★ ★★ 2026-12-02 12h 修订审计轮 P1-4：★ **不再读 protocol、也不再传它** ★★
//
//	★ 原实现先 `SELECT COALESCE(protocol,'') FROM providers` 再把该值当
//	  「端点行的协议键」传下去 ⇒ ★ 两把尺子不同源（★ 这边是供应商行、★
//	  localservice 那边是目录表 ★）⇒ ★ 且 'adaptive' 永远匹配不上端点行 ★
//	★ ⇒ ★ 现在协议键**不由调用方给**（★ SQL 按 kind='local' 取该供应商的
//	  **全部**端点行 ★）⇒ ★ 这条读查询**整个删掉** ⇒ ★ 少一次往返、★
//	  且少一个「读失败就静默跳过对齐」的失败面 ★
//
// ★ best-effort：对齐失败不阻断调用方的成功返回（改地址本身已落库）—— 但留日志。
func (h *Handler) syncLocalProviderEndpoint(ctx context.Context, providerID int, baseURL string) {
	res, err := provider.SyncLocalEndpointBaseURL(ctx, h.db, providerID, baseURL)
	if err != nil {
		slog.Warn("local provider: sync endpoint base_url failed",
			"provider_id", providerID, "error", err)
		return
	}
	if res.Changed {
		slog.Info("local provider: synced endpoint base_url",
			"provider_id", providerID, "base_url", baseURL,
			"rows_changed", res.ChangedProtocols)
	}
}

// defaultLocalBaseURLForCode 返回本地托管类型的默认端点（与 migration 671
// capabilities.default_port 一致）。
//
// ★ 主机**不再写死回环**：★ 走「本部署的首选本地主机」（★ `localservice.PrimaryHost` ★
//
//	—— ★ 容器内是 host.docker.internal、★ 原生是 127.0.0.1 ★）⇒ ★ 容器化部署下
//	写出的地址**指向宿主上的服务**、★ 而不是**容器自己** ★
//
// code 形态在仓库里有两种来源：migration 671 用短 code（ollama/mlx/...），
// scripts/local-models/register-local-provider.sh 用 local- 前缀 catalog code
// （local-ollama / local-mlx-lm / local-mlx-dspark / ...）。这里两种都接受：
// 剥掉 local- 前缀后匹配，mlx 的变体后缀一并归一——否则 repair 回退默认
// 端口的分支对其中一种命名永远失效（2026-09-07 审计 P2）。
func defaultLocalBaseURLForCode(catalogCode string) string {
	return defaultLocalBaseURLForHost(catalogCode, localservice.PrimaryHost())
}

// defaultLocalBaseURLForHost 是上面那个函数的**可测内核**（★ 主机作为参数 ★）。
//
// ★ 为什么把主机做成参数：★ 「容器内是 host.docker.internal、★ 原生是 127.0.0.1」
//
//	这件事**由部署形态决定**、★ 不是函数的常量 ⇒ ★ 单测要能钉住**两种**形态 ⇒
//	★ 于是把主机提成参数、★ 由 `defaultLocalBaseURLForCode` 注入真实口径 ★
func defaultLocalBaseURLForHost(catalogCode, host string) string {
	code := strings.ToLower(strings.TrimSpace(catalogCode))
	code = strings.TrimPrefix(code, "local-")
	if host = strings.TrimSpace(host); host == "" {
		host = "127.0.0.1"
	}
	base := func(port, suffix string) string {
		return "http://" + net.JoinHostPort(host, port) + suffix
	}
	switch code {
	case "ollama":
		return base("11434", "/v1")
	case "mlx", "mlx-lm", "mlx-dspark":
		return base("8080", "/v1")
	case "llamacpp":
		return base("8082", "/v1")
	case "lmstudio":
		return base("1234", "/v1")
	case "vllm":
		return base("8000", "/v1")
	case "whisper-cpp":
		// whisper.cpp 端点全在根路径（/inference），base 不带 /v1
		// （migration 910，2026-10-26 多模态标准接口轮）。
		return base("8081", "")
	case "whisper-cpp-large":
		return base("8082", "")
	case "macos-say":
		return base("8086", "/v1")
	default:
		return ""
	}
}

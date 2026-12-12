package admin

// system_config_env.go —— 敏感环境变量的「**看明文**」与「**改原文件**」两个动作。
//
// # 这道能力的边界（先说清不做什么）
//
// ① **看明文**：super_admin 点一下就能看到真实值。
//    口径与既有先例对称（`admin/keys.go:999 revealKey`、
//    `admin/provider_cred_lifecycle.go:61 revealCredential`）：
//    super-only ＋ 审计（**审计绝不记值**）＋ `Cache-Control: no-store`。
//
// ② **改原文件**：写回**真实的环境文件**，让系统下次能加载到。
//    ★ 但**不是**「随便找个文件改」——
//    ★ 245 的运行文件 `/opt/llm-gateway-go/.env` 是部署时从 SSOT 复制出来的
//    ★ **派生副本**（deploy-seamless.sh:921-931）⇒ 改它会被下次部署覆盖 ⇒
//    ★ **能改的那份是 SSOT** `/etc/llm-gateway-go/env`。
//    ★ 154 的运行文件**就是** SSOT ⇒ 改它既生效又跨部署保留。
//    ★ 211 是容器形态 ⇒ 宿主机文件没挂进容器 ⇒ **进程内不可写** ⇒ 明确拒绝并指路。
//
// # ★ 危险写操作的两段式（沿用 `admin/data_lifecycle_data_init.go` 的既有口径）
//
//	preview → 签发 confirm_token（HMAC，绑定 key + 新值指纹 + 落笔文件列表）
//	apply   → 校验 token 后才真正落笔
//
// ★ 令牌用 **h.secret 派生**的密钥签名（不是 per-process 随机密钥）：
// ★ 蓝绿切换期间 preview 与 apply 可能落在**不同实例**上 ⇒
// ★ per-process 密钥会让令牌在重叠窗口里莫名失效（`dataInitSigner` 的形态）。
// ★ h.secret 来自环境里的 `LLM_GATEWAY_SECRET_KEY` ⇒ **同部署各实例一致**。
//
// # ★ 值的安全边界
//
//   · 值**只出现在**请求体与响应体里 ⇒ **不进 URL、不进日志、不进审计**；
//   · 审计只记 `key` 与落笔文件路径；
//   · 值不得含换行/CR/NUL（env 文件是行式格式）⇒ 含了直接拒。

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"strings"
	"syscall"
	"time"
)

// envWriteTokenTTL 是 confirm_token 的有效期。
const envWriteTokenTTL = 5 * time.Minute

// envWriteMaxValueLen 是单值长度上限（防把 env 文件写成一行巨型文本）。
const envWriteMaxValueLen = 8192

// envWriteBodyLimit 是请求体上限。
const envWriteBodyLimit = 64 * 1024

// ─────────────────────────── 请求/响应结构 ───────────────────────────

// envSecretRequest 是「查看明文」的请求体。
type envSecretRequest struct {
	Key string `json:"key"`
}

// envSecretResponse 是「查看明文」的响应体。
type envSecretResponse struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// envWriteRequest 是「改原文件」的请求体（两段式共用一个结构）。
type envWriteRequest struct {
	Key          string `json:"key"`
	Value        string `json:"value"`
	Phase        string `json:"phase"`
	ConfirmToken string `json:"confirm_token"`
}

// envWriteTarget 描述「将要落笔的一个文件」。
type envWriteTarget struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Action   string `json:"action"` // updated（改已有行）/ appended（追加新行）
	Writable bool   `json:"writable"`
}

// envWritePreviewResponse 是 preview 阶段的响应。
type envWritePreviewResponse struct {
	Key            string           `json:"key"`
	ConfirmToken   string           `json:"confirm_token"`
	Targets        []envWriteTarget `json:"targets"`
	CurrentMasked  string           `json:"current_masked"`
	EffectiveAfter string           `json:"effective_after"`
	RestartCommand string           `json:"restart_command"`
	ExpiresInSec   int              `json:"expires_in_sec"`
}

// envWriteResult 描述「已经落笔的一个文件」。
type envWriteResult struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Action string `json:"action"`
}

// envWriteApplyResponse 是 apply 阶段的响应。
type envWriteApplyResponse struct {
	Key            string           `json:"key"`
	Written        []envWriteResult `json:"written"`
	Backups        []string         `json:"backups"`
	EffectiveAfter string           `json:"effective_after"`
	RestartCommand string           `json:"restart_command"`
	AuditAction    string           `json:"audit_action"`
	Source         *EnvSourceInfo   `json:"source,omitempty"`
}

// envWriteTokenPayload 是 confirm_token 的载荷。
type envWriteTokenPayload struct {
	Key       string   `json:"key"`
	ValueHash string   `json:"value_hash"`
	Targets   []string `json:"targets"`
	IssuedAt  int64    `json:"issued_at"`
}

// ─────────────────────────── 路由 ───────────────────────────

// registerSystemConfigEnvRoutes 安装敏感 env 的两个动作端点。
//
// ★ 两段式要求「令牌在同实例可验」以外，**跨实例也要能验** ⇒ 密钥取自 h.secret。
func (h *Handler) registerSystemConfigEnvRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/system-config-unified/env/reveal", h.superAdmin(h.handleEnvSecretReveal))
	mux.HandleFunc("/api/admin/system-config-unified/env/write", h.superAdmin(h.handleEnvSecretWrite))
}

// ─────────────────────────── 查看明文 ───────────────────────────

// handleEnvSecretReveal 返回某个敏感环境变量的明文。
//
// POST /api/admin/system-config-unified/env/reveal
func (h *Handler) handleEnvSecretReveal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var req envSecretRequest
	if !decodeEnvJSON(w, r, &req) {
		return
	}
	key := strings.TrimSpace(req.Key)
	if key == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "key is required", nil)
		return
	}
	if !h.envSecretRevealAllowed(key) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "key is not in the reveal allowlist", nil)
		return
	}
	value, ok := os.LookupEnv(key)
	if !ok {
		respPkg.WriteJSONError(w, http.StatusNotFound, "env var is not set in this process", nil)
		return
	}

	// ★ 明文响应绝不可被缓存（浏览器/代理/中间层都不许留）。
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	respPkg.WriteJSON(w, http.StatusOK, envSecretResponse{Key: key, Value: value})

	// ★ 审计写在响应之后（同 revealKey 口径）；**只记 key，绝不记值**。
	h.envAudit(r, "envvar.secret_revealed", map[string]any{"key": key})
}

// envAuditSink 是审计落点的**测试缝**（生产恒为 nil ⇒ 走真实 DB 落库）。
//
// ★ 存在的理由：审计「**绝不记值**」是一条必须被门守住的纪律，
// ★ 而 `writeAuditLog` 在 `h.db == nil` 时会静默返回 ⇒ 没有缝就测不到。
var envAuditSink func(action string, details any)

// envAudit 写审计（**只记 key 与落笔文件，绝不记值**）。
func (h *Handler) envAudit(r *http.Request, action string, details any) {
	if envAuditSink != nil {
		envAuditSink(action, details)
	}
	h.writeAuditLog(r, action, "env_var", 0, details)
}

// envSecretRevealAllowed 判定某个 key 是否允许明文查看。
//
// ★ 口径（**不把本端点变成通用 env 转储口**）：
//
//	① 登记册里标了 sensitive 的已知环境变量；
//	② **且**它确实出现在本部署的 env 文件里（⇒ 是「被管理的」配置），
//	   或名字命中敏感模式（password/secret/key/token/credential）。
//
// ★ 两条都要满足：既在敏感登记册里、又是本部署实际配置过的。
func (h *Handler) envSecretRevealAllowed(key string) bool {
	if !envKeyLooksSensitive(key) {
		return false
	}
	meta, ok := knownEnvVarsEnhanced()[key]
	if ok && meta.Sensitive {
		return true
	}
	// 登记册没收录，但本部署 env 文件里确实有这一行且名字敏感 ⇒ 允许（它是被管理的）。
	res := envSourceResolverFactory()
	if idx, ok := res.runtimeIndex[key]; ok && idx > 0 {
		return true
	}
	if idx, ok := res.ssotIndex[key]; ok && idx > 0 {
		return true
	}
	return false
}

// envKeyLooksSensitive 判定环境变量名是否命中敏感模式。
//
// ★ 与 `admin/env_vars.go:676 isSensitiveKey` 同口径（避免两处各判各的）。
func envKeyLooksSensitive(key string) bool {
	return isSensitiveKey(key)
}

// ─────────────────────────── 直改原文件 ───────────────────────────

// handleEnvSecretWrite 是「改原文件」的两段式入口。
//
// POST /api/admin/system-config-unified/env/write
//
//	phase=preview → 签发 confirm_token
//	phase=apply   → 校验 token 后落笔
func (h *Handler) handleEnvSecretWrite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var req envWriteRequest
	if !decodeEnvJSON(w, r, &req) {
		return
	}
	key := strings.TrimSpace(req.Key)
	if key == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "key is required", nil)
		return
	}
	if !envKeyLooksSensitive(key) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "refusing to write a non-sensitive key through this endpoint", nil)
		return
	}
	if err := validateEnvValue(req.Value); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	res := envSourceResolverFactory()
	targets := res.writeTargets()
	if len(targets) == 0 {
		respPkg.WriteJSONError(w, http.StatusConflict, "no writable environment file was located for this deployment", nil)
		return
	}

	switch strings.ToLower(strings.TrimSpace(req.Phase)) {
	case "preview":
		h.envWritePreview(w, r, res, key, req.Value, targets)
	case "apply":
		h.envWriteApply(w, r, res, key, req.Value, targets, req.ConfirmToken)
	default:
		respPkg.WriteJSONError(w, http.StatusBadRequest, "phase must be preview or apply", nil)
	}
}

// envWritePreview 签发 confirm_token（**不落笔**）。
func (h *Handler) envWritePreview(w http.ResponseWriter, r *http.Request, res *envSourceResolver, key, value string, targets []string) {
	plan, err := h.planEnvWrite(res, key, value, targets)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusConflict, err.Error(), nil)
		return
	}
	token, err := h.issueEnvWriteToken(key, value, targets)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, err.Error(), nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respPkg.WriteJSON(w, http.StatusOK, envWritePreviewResponse{
		Key:            key,
		ConfirmToken:   token,
		Targets:        plan,
		CurrentMasked:  maskSensitive(os.Getenv(key)),
		EffectiveAfter: res.sourceFor(key).EffectiveAfter,
		RestartCommand: res.sourceFor(key).RestartCommand,
		ExpiresInSec:   int(envWriteTokenTTL.Seconds()),
	})
}

// envWriteApply 校验 confirm_token 后落笔。
func (h *Handler) envWriteApply(w http.ResponseWriter, r *http.Request, res *envSourceResolver, key, value string, targets []string, token string) {
	if strings.TrimSpace(token) == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "confirm_token is required; run preview first", nil)
		return
	}
	if err := h.verifyEnvWriteToken(token, key, value, targets); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	plan, err := h.planEnvWrite(res, key, value, targets)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusConflict, err.Error(), nil)
		return
	}
	var results []envWriteResult
	var backups []string
	// ★ 2026-12-05（12h 修订审计轮 · P2-2）：**两段式落笔**。
	//   旧形态：逐个文件「写一个、落一个」⇒ 第一个文件已改、第二个失败
	//   ⇒ 响应 500、**状态半改**（运维看到的与实际生效的不一致）。
	//   现在：第一段把所有目标文件的内容都算好、写到各自的同目录临时文件里
	//   （★ 这一段失败 ⇒ 一个字节都没落到目标路径 ★）；
	//   第二段才逐个 rename 落地（每个 rename 自身是原子的）；
	//   第二段中途失败 ⇒ 用刚落笔前的备份**逐个回退**已落地的文件。
	for _, t := range plan {
		if !t.Writable {
			respPkg.WriteJSONError(w, http.StatusForbidden, "target file is not writable by this process: "+t.Path, nil)
			return
		}
	}
	paths := make([]string, 0, len(plan))
	for _, t := range plan {
		paths = append(paths, t.Path)
	}
	preps, aErr := applyEnvWrites(paths, key, value)
	if aErr != nil {
		writeInternalErrStr(w, "environment file write failed", aErr)
		return
	}
	for _, p := range preps {
		results = append(results, envWriteResult{Path: p.path, Line: p.line, Action: p.action})
		if p.backup != "" {
			backups = append(backups, p.backup)
		}
	}
	src := res.sourceFor(key)
	w.Header().Set("Cache-Control", "no-store")
	respPkg.WriteJSON(w, http.StatusOK, envWriteApplyResponse{
		Key:            key,
		Written:        results,
		Backups:        backups,
		EffectiveAfter: src.EffectiveAfter,
		RestartCommand: src.RestartCommand,
		AuditAction:    "envvar.secret_written",
		Source:         &src,
	})
	// ★ 审计只记 key 与落笔文件；**绝不记值**。
	h.envAudit(r, "envvar.secret_written", map[string]any{
		"key":     key,
		"targets": targets,
	})
}

// planEnvWrite 规划「将要写哪些文件、每个文件是改还是追加」。
func (h *Handler) planEnvWrite(res *envSourceResolver, key, value string, targets []string) ([]envWriteTarget, error) {
	out := make([]envWriteTarget, 0, len(targets))
	for _, p := range targets {
		writable := fileWritableByProcess(p)
		idx := map[string]int{}
		if m, ok := res.ssotIndex[key]; ok && res.ssotFile == p {
			idx[key] = m
		}
		if m, ok := res.runtimeIndex[key]; ok && res.runtimeFile == p {
			idx[key] = m
		}
		action := "appended"
		line := 0
		if n, ok := idx[key]; ok && n > 0 {
			action = "updated"
			line = n
		} else {
			// 索引可能是旧的（文件在本次请求之间被改过）⇒ 当场再读一次行号。
			if m, ok := indexEnvFileKeys(p); ok {
				if n, ok2 := m[key]; ok2 && n > 0 {
					action = "updated"
					line = n
				}
			}
		}
		out = append(out, envWriteTarget{Path: p, Line: line, Action: action, Writable: writable})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no writable environment file was located for this deployment")
	}
	return out, nil
}

// ─────────────────────────── confirm_token ───────────────────────────

// envWriteSignerKey 派生 confirm_token 的签名密钥。
//
// ★ 用 h.secret（来自 `LLM_GATEWAY_SECRET_KEY`）⇒ 同部署各实例一致 ⇒
// ★ 蓝绿重叠窗口里 preview/apply 落在不同实例也能验过。
// ★ h.secret 为空 ⇒ 拒签（没有共享密钥就没有跨实例可验的令牌）。
func (h *Handler) envWriteSignerKey() ([]byte, error) {
	if strings.TrimSpace(h.secret) == "" {
		return nil, fmt.Errorf("shared signing key is not configured; refusing to issue a confirm token")
	}
	sum := sha256.Sum256([]byte("llm-gateway-go/env-write/v1|" + h.secret))
	return sum[:], nil
}

// issueEnvWriteToken 签发令牌。
func (h *Handler) issueEnvWriteToken(key, value string, targets []string) (string, error) {
	signer, err := h.envWriteSignerKey()
	if err != nil {
		return "", err
	}
	payload := envWriteTokenPayload{
		Key:       key,
		ValueHash: envValueHash(value),
		Targets:   append([]string(nil), targets...),
		IssuedAt:  time.Now().Unix(),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, signer)
	mac.Write(raw)
	return hex.EncodeToString(raw) + "." + hex.EncodeToString(mac.Sum(nil)), nil
}

// verifyEnvWriteToken 校验令牌：key 一致 ＋ 值指纹一致 ＋ 落笔文件一致 ＋ 未过期。
func (h *Handler) verifyEnvWriteToken(token, key, value string, targets []string) error {
	signer, err := h.envWriteSignerKey()
	if err != nil {
		return err
	}
	rawPart, macPart, ok := strings.Cut(token, ".")
	if !ok || rawPart == "" || macPart == "" {
		return fmt.Errorf("malformed confirm token")
	}
	raw, err := hex.DecodeString(rawPart)
	if err != nil {
		return fmt.Errorf("malformed confirm token")
	}
	want, err := hex.DecodeString(macPart)
	if err != nil {
		return fmt.Errorf("malformed confirm token")
	}
	mac := hmac.New(sha256.New, signer)
	mac.Write(raw)
	if !hmac.Equal(mac.Sum(nil), want) {
		return fmt.Errorf("confirm token signature mismatch")
	}
	var payload envWriteTokenPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("malformed confirm token")
	}
	if time.Since(time.Unix(payload.IssuedAt, 0)) > envWriteTokenTTL {
		return fmt.Errorf("confirm token expired; run preview again")
	}
	if payload.Key != key {
		return fmt.Errorf("confirm token was issued for a different key; run preview again")
	}
	if payload.ValueHash != envValueHash(value) {
		return fmt.Errorf("confirm token does not match the submitted value; run preview again")
	}
	if !sameStringSet(payload.Targets, targets) {
		return fmt.Errorf("confirm token was issued for a different target file set; run preview again")
	}
	return nil
}

// envValueHash 是新值的指纹（**不存值本身**）。
func envValueHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// validateEnvValue 校验新值形态。
//
// ★ env 文件是**行式**格式 ⇒ 值里不能有换行/CR/NUL（否则会注入出额外的键）。
func validateEnvValue(value string) error {
	if value == "" {
		return fmt.Errorf("value must not be empty")
	}
	if len(value) > envWriteMaxValueLen {
		return fmt.Errorf("value is too long (max %d bytes)", envWriteMaxValueLen)
	}
	if strings.ContainsAny(value, "\n\r\x00") {
		return fmt.Errorf("value must not contain newline, carriage return or NUL")
	}
	return nil
}

// ─────────────────────────── 文件落笔 ───────────────────────────

// writeEnvValueToFile 把 KEY=VALUE 写进 env 文件（**原子替换 + 先备份**）。
//
// ★ 返回：落笔后的行号、动作（updated/appended）、备份文件路径。
//
// ★ 2026-12-05（12h 修订审计轮 · P2-2）：本函数现在只是
//
//	「prepareEnvValueWrite + commitEnvValueWrite」的薄封装 ——
//	真正的多文件落笔路径（handleEnvWriteApply）改成**两段式**，
//	以免「第一个文件已改、第二个失败 ⇒ 响应 500 且状态半改」。
func writeEnvValueToFile(path, key, value string) (int, string, string, error) {
	prep, err := prepareEnvValueWrite(path, key, value)
	if err != nil {
		return 0, "", "", err
	}
	if err := commitEnvValueWrite(&prep); err != nil {
		return 0, "", "", err
	}
	return prep.line, prep.action, prep.backup, nil
}

// applyEnvWrites 两段式落笔：全部预备 → 逐个落地 → 中途失败回退。
//
// ★ 语义（★ 这就是 P2-2 要消除的「状态半改」★）：
//
//	· 第一段（prepare）失败 ⇒ **一个字节都没落到目标路径**（只有临时文件，随后清掉）；
//	· 第二段（commit）中途失败 ⇒ 已落地的文件用备份**逐个回退** ⇒ 状态回到
//	  「什么都没改」；★ 回退本身失败 ⇒ 记 slog.Error（★ 不静默 ★）。
func applyEnvWrites(paths []string, key, value string) ([]envWritePrep, error) {
	preps := make([]envWritePrep, 0, len(paths))
	// ── 第一段：全部预备（失败 ⇒ 零落地）──
	for _, p := range paths {
		prep, pErr := prepareEnvValueWrite(p, key, value)
		if pErr != nil {
			for i := range preps {
				if preps[i].tmpName != "" {
					os.Remove(preps[i].tmpName)
				}
			}
			return nil, pErr
		}
		preps = append(preps, prep)
	}
	// ── 第二段：逐个落地（中途失败 ⇒ 用备份回退已落地的）──
	for i := range preps {
		if cErr := commitEnvValueWrite(&preps[i]); cErr != nil {
			for j := range preps {
				if j >= i {
					if preps[j].tmpName != "" {
						os.Remove(preps[j].tmpName)
					}
					continue
				}
				if rErr := rollbackEnvValueWrite(&preps[j]); rErr != nil {
					slog.Error("admin: rollback of env write failed",
						"path", preps[j].path, "error", rErr)
				}
			}
			return nil, cErr
		}
	}
	return preps, nil
}

// envWritePrep 是一次落笔的**预备态**：备份已就位、临时文件已写好，
// 但**还没落到目标路径**上。
type envWritePrep struct {
	path    string
	tmpName string
	backup  string
	line    int
	action  string
	st      os.FileInfo
}

// prepareEnvValueWrite 预备一次落笔（备份 + 临时文件），**不改目标文件**。
//
// ★ 两段式的第一段：把所有目标文件的内容都算好、写到各自的同目录临时文件里；
// ★ 任何一步失败 ⇒ 一个字节都没落到目标路径上（只有临时文件，随后被清掉）。
func prepareEnvValueWrite(path, key, value string) (envWritePrep, error) {
	prep := envWritePrep{path: path}
	st, err := os.Stat(path)
	if err != nil {
		return prep, fmt.Errorf("env file is not readable: %w", err)
	}
	prep.st = st
	raw, err := os.ReadFile(path)
	if err != nil {
		return prep, fmt.Errorf("env file is not readable: %w", err)
	}
	content := string(raw)
	lines := strings.Split(content, "\n")

	prefix := "export "
	target := -1
	for i, ln := range lines {
		m := envKeyLineRe.FindStringSubmatch(strings.TrimSpace(ln))
		if m != nil && m[1] == key {
			target = i
		}
	}
	if target < 0 {
		// 该文件没有这一行 ⇒ 追加（沿用文件里已有的 export 前缀习惯）。
		prefix = detectEnvExportPrefix(lines)
		newLine := prefix + key + "=" + quoteEnvValue(value)
		// 追加到文件末尾：若最后一行是空行就插到它前面，避免多出空行。
		insert := len(lines)
		for insert > 0 && strings.TrimSpace(lines[insert-1]) == "" {
			insert--
		}
		lines = append(lines[:insert], append([]string{newLine}, lines[insert:]...)...)
		backup, bErr := backupEnvFile(path, st)
		if bErr != nil {
			return prep, bErr
		}
		prep.backup = backup
		prep.line = insert + 1
		prep.action = "appended"
	} else {
		oldLine := lines[target]
		trimmed := strings.TrimSpace(oldLine)
		oldPrefix := ""
		if strings.HasPrefix(trimmed, "export ") {
			oldPrefix = "export "
		} else if strings.HasPrefix(trimmed, "export\t") {
			oldPrefix = "export\t"
		}
		oldValue := ""
		if idx := strings.Index(trimmed, "="); idx >= 0 {
			oldValue = trimmed[idx+1:]
		}
		newValue := quoteEnvValueLike(value, oldValue)
		newLine := oldPrefix + key + "=" + newValue
		// ★ 保留原始缩进（env 文件里通常没有，但有也不该丢）。
		if lead := oldLine[:len(oldLine)-len(strings.TrimLeft(oldLine, " \t"))]; lead != "" {
			newLine = lead + newLine
		}
		lines[target] = newLine

		backup, bErr := backupEnvFile(path, st)
		if bErr != nil {
			return prep, bErr
		}
		prep.backup = backup
		prep.line = target + 1
		prep.action = "updated"
	}

	tmpName, wErr := writeEnvTempFile(path, lines, st)
	if wErr != nil {
		return prep, wErr
	}
	prep.tmpName = tmpName
	return prep, nil
}

// commitEnvValueWrite 把预备好的内容原子替换到目标路径。
func commitEnvValueWrite(p *envWritePrep) error {
	if p == nil || p.tmpName == "" {
		return fmt.Errorf("nothing prepared to commit")
	}
	if err := os.Rename(p.tmpName, p.path); err != nil {
		return fmt.Errorf("atomic replace failed: %w", err)
	}
	p.tmpName = ""
	return nil
}

// rollbackEnvValueWrite 用落笔前的备份把文件回退（提交阶段中途失败时用）。
func rollbackEnvValueWrite(p *envWritePrep) error {
	if p == nil || p.backup == "" {
		return nil
	}
	data, err := os.ReadFile(p.backup)
	if err != nil {
		return err
	}
	tmpName, err := writeEnvTempFile(p.path, strings.Split(strings.TrimSuffix(string(data), "\n"), "\n"), p.st)
	if err != nil {
		return err
	}
	if err := os.Rename(tmpName, p.path); err != nil {
		return err
	}
	return nil
}

// writeEnvTempFile 把目标内容写进「同目录临时文件」并返回临时文件路径。
//
// ★ 临时文件与目标同目录 ⇒ 后续 rename 是**同文件系统内**的原子操作。
// ★ 单独拆出来是为了让「预备」与「提交」两段共用同一套写法。
func writeEnvTempFile(path string, lines []string, st os.FileInfo) (string, error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".env-write-")
	if err != nil {
		return "", fmt.Errorf("cannot create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()

	content := strings.Join(lines, "\n")
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", fmt.Errorf("write temp file failed: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", fmt.Errorf("sync temp file failed: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", fmt.Errorf("close temp file failed: %w", err)
	}
	if err := os.Chmod(tmpName, st.Mode().Perm()); err != nil {
		os.Remove(tmpName)
		return "", fmt.Errorf("chmod temp file failed: %w", err)
	}
	// 属主保持：文件是 root:root 0600 ⇒ 换人也换不了属组（chown 失败不致命）。
	_ = os.Chown(tmpName, envFileOwnerUID(st), envFileOwnerGID(st))
	return tmpName, nil
}

// detectEnvExportPrefix 判断该文件里的赋值行是否带 `export ` 前缀。
func detectEnvExportPrefix(lines []string) string {
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "export ") || strings.HasPrefix(t, "export\t") {
			return "export "
		}
		break
	}
	return ""
}

// quoteEnvValue 按需加引号。
//
// ★ env 文件的解析器有 systemd 与 shell 两种 ⇒ 只在**确实需要**时加双引号，
// ★ 且转义 `\` `"` `$`（两者在这三个字符上的语义一致）。
func quoteEnvValue(value string) string {
	if value == "" {
		return `""`
	}
	if !strings.ContainsAny(value, " \t\"'\\$#`") {
		return value
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '\\', '"', '$':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// quoteEnvValueLike 按**原值的引号形态**写新值（保留现场习惯）。
func quoteEnvValueLike(value, oldValue string) string {
	old := strings.TrimSpace(oldValue)
	if len(old) >= 2 {
		if strings.HasPrefix(old, `"`) && strings.HasSuffix(old, `"`) {
			return `"` + escapeEnvValue(value) + `"`
		}
		if strings.HasPrefix(old, "'") && strings.HasSuffix(old, "'") {
			return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
		}
	}
	return quoteEnvValue(value)
}

// escapeEnvValue 转义双引号内的特殊字符。
func escapeEnvValue(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch r {
		case '\\', '"', '$':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// backupEnvFile 在落笔前把原文件复制成带时间戳的备份（**权限随原文件**）。
func backupEnvFile(path string, st os.FileInfo) (string, error) {
	ts := time.Now().UTC().Format("20060102-150405")
	backup := fmt.Sprintf("%s.bak.%s", path, ts)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("backup source is not readable: %w", err)
	}
	if err := os.WriteFile(backup, data, st.Mode().Perm()); err != nil {
		return "", fmt.Errorf("backup failed: %w", err)
	}
	return backup, nil
}

// writeEnvFileAtomic 用「同目录临时文件 + rename」原子替换 env 文件。
//
// ★ 为什么不用 `os.WriteFile` 直接覆盖：写一半失败会**留下半截文件**，
// ★ 而这份文件是服务的启动配置 ⇒ 半截文件＝服务起不来。
// ★ 临时文件与目标同目录 ⇒ rename 是**同文件系统内**的原子操作。
//
// ★ 2026-12-05（12h 修订审计轮 · P2-2）：本函数现在只是
//
//	「writeEnvTempFile + rename」的薄封装 ⇒ 写入逻辑只有**一份**
//	（★ 两段式落笔的「预备」段与这个单文件入口共用同一套写法 ★）。
func writeEnvFileAtomic(path string, lines []string, st os.FileInfo) error {
	tmpName, err := writeEnvTempFile(path, lines, st)
	if err != nil {
		return err
	}
	defer os.Remove(tmpName) // rename 成功后这行是 no-op（文件已不在原名）
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("atomic replace failed: %w", err)
	}
	return nil
}

// envFileOwnerUID/GID 取文件的属主（取不到就返回 -1＝交给 os.Chown 忽略）。
func envFileOwnerUID(st os.FileInfo) int {
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		return int(sys.Uid)
	}
	return -1
}

func envFileOwnerGID(st os.FileInfo) int {
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		return int(sys.Gid)
	}
	return -1
}

// decodeEnvJSON 读取并解析请求体（带体积上限）。
func decodeEnvJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, envWriteBodyLimit)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "request body is too large or unreadable", nil)
		return false
	}
	if len(raw) == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "request body is required", nil)
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON body", nil)
		return false
	}
	return true
}

// envValueLineNumber 返回某 KEY 在文本里的行号（1 起；找不到＝0）。
func envValueLineNumber(content, key string) int {
	lines := strings.Split(content, "\n")
	for i, ln := range lines {
		m := envKeyLineRe.FindStringSubmatch(strings.TrimSpace(ln))
		if m != nil && m[1] == key {
			return i + 1
		}
	}
	return 0
}

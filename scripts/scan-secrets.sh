#!/usr/bin/env bash
# requires-bash: 4
# ★ 本脚本用了 bash 4+ 特性 ⇒ macOS 自带 bash 3.2 跑不了 ⇒ 运行前提是 bash ≥ 4（Linux 主机）。
#   ⇒ 这条声明把它从「隐含前提」变成**可检查的事实**（sql/schema/shell_bash_prereq_declaration_gate_test.go）。
# ─────────────────────────────────────────────────────────────────────────────
# scan-secrets.sh — SI-LLM-Gateway 敏感信息扫描器
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

# ⇒ ★ bash>=4 运行时守卫（2026-10-27 审计：与 check-and-fix-missing-tables.sh 同款）。
#   背景：sync-to-github.sh 自身用 bash5 跑，但本脚本经 `#!/usr/bin/env bash`
#   落回 PATH 上第一个 bash —— macOS /bin/bash 3.2 下 `declare -A` 报错后
#   脚本**继续跑完并打印 findings 0（假绿）** ⇒ 敏感信息门形同虚设。
#   ⇒ 守卫把这条失败形态从「假绿」变成「响亮拒绝」；bash≥4 环境零行为变化。
if [[ -z "${BASH_VERSINFO[0]:-}" || "${BASH_VERSINFO[0]}" -lt 4 ]]; then
  printf '%s\n' \
    "FATAL: scan-secrets.sh requires bash >= 4 (uses declare -A associative arrays); got: ${BASH_VERSION:-unknown}." >&2
  printf '%s\n' \
    "  A bash 3.2 run would fail open (exit 0 with findings 0) — refusing to scan." >&2
  exit 64
fi

# ★ ★ ★ 口径确定化：★ 显式钉死 locale（★ 2026-11-09 第十三轮 ★）★★★
#   ★ 为什么必须钉：★ 本脚本的匹配语义【★ 完全依赖 locale ★】——
#     · `[[ "$content" =~ $pat ]]` 走【★ 本机 libc 的 regcomp ★】，
#       而 regcomp 的字符语义【★ 由 locale 决定 ★】：
#       ★ `C`/`POSIX` 下非 ASCII 按【★ 字节 ★】计数、`C.UTF-8` 下按【★ 字符 ★】计数
#         ⇒ 形如 `{4,}` / `{8,}` 的阈值判定【★ 随 locale 变 ★】；
#       ★ 词边界（`\b`）的"词字符"定义【★ 也随 locale 变 ★】
#         （★ `C.UTF-8` 下非 ASCII 字母算词字符 ⇒ 边界判定更严 ★）。
#     · 而本脚本【★ 从不设置 locale ★】⇒ ★ 读数随宿主机环境而变 ★
#       ⇒ ★ 同一棵树、★ 同一扫描面、★ 不同机器给出不同读数 ★
#       ⇒ ★ 而它【★ 不报错、★ 不计数、★ 不让任何门变红 ★】。
#   ★ ★ 实测（★ 树态 `2f26e91eb` ★、★ 扫描面 18211 个文件 ★）：
#     ★ macOS(C.UTF-8) **180** 条 ／ macOS(C) **185** 条 ／
#     ★ glibc(C.UTF-8) **1325** 条 ／ glibc(POSIX) **1332** 条
#     ⇒ ★ 平台差 1145 条（★ 100% 是 INTERNAL_IP 一族 ★）／ locale 差 5～7 条 ★。
#   ★ ★ 为什么钉 `C` 而不是 `C.UTF-8`：
#     ① ★ `C` 是【★ 唯一在任何精简镜像里都存在 ★】的 locale（★ `C.UTF-8` 需要镜像额外提供 ★）
#       ⇒ ★ 钉 `C.UTF-8` 在精简镜像上会【★ 静默退化回 POSIX/C ★】⇒ ★ 又变成"看机器" ★；
#     ② ★ 这是【★ 仓内既有成文规矩 ★】：★ scripts/guards/check-shell-fullwidth-var.sh:41
#       ★ 写着「★ 不要依赖宿主 locale，★ 要么显式 `LC_ALL=C` ★」★
#       ⇒ ★ 仓内 20+ 个脚本都显式 `LC_ALL=C` ⇒ ★ 本脚本只是【★ 没遵守 ★】★
#       ⇒ ★ 这里是【★ 回归合规 ★】而不是【★ 新立规矩 ★】。
#   ★ ★ 与「★ 机制 A 的修法 ★」是【★ 配套 ★】的、★ 不是各自独立的：
#     ★ 规则里的 `\b` 换成可移植形态后，★ 其语义是【★ ASCII 词边界 ★】——
#     ★ 而 glibc 在 `C.UTF-8` 下的 `\b` 是【★ Unicode 词边界 ★】★
#     ⇒ ★ 只换形态、不钉 locale ⇒ ★ CI 侧读数会跳 **+551** 条
#       （★ 中文文档里【★ 非 ASCII 紧邻着四段 IPv4 ★】这类形态 ★）
#     ⇒ ★ 钉了 `LC_ALL=C` ⇒ ★ 两侧语义【★ 完全一致 ★】⇒ ★ CI 侧读数只动几条 ★。
export LC_ALL=C
export LANG=C

MODE="normal"
PATHS=(".")
FORMAT="text"
TRACKED_ONLY=0
BASELINE_FILE=""
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
RULES_FILE="$SCRIPT_DIR/scan-secrets.config"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

if [[ -t 1 ]]; then
  RED=$'\033[0;31m'; YELLOW=$'\033[0;33m'; GREEN=$'\033[0;32m'
  BLUE=$'\033[0;34m'; BOLD=$'\033[1m'; RESET=$'\033[0m'
else
  RED=""; YELLOW=""; GREEN=""; BLUE=""; BOLD=""; RESET=""
fi

REPO_ROOT_OVERRIDE=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --mode=*)        MODE="${1#*=}" ;;
    --paths)         shift; PATHS=("$@"); break ;;
    --paths=*)       PATHS=("${1#*=}") ;;
    --format=*)      FORMAT="${1#*=}" ;;
    --baseline=*)    BASELINE_FILE="${1#*=}" ;;
    --tracked-only)  TRACKED_ONLY=1 ;;
    --repo-root=*)   REPO_ROOT_OVERRIDE="${1#*=}" ;;
    --help|-h) sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "Unknown arg: $1" >&2; exit 2 ;;
  esac
  shift
done

if [[ -n "$REPO_ROOT_OVERRIDE" ]]; then
  REPO_ROOT="$REPO_ROOT_OVERRIDE"
fi

case "$MODE" in
  strict|normal|permissive) ;;
  *) echo "Invalid --mode: $MODE" >&2; exit 2 ;;
esac

RULES_CATEGORY=(); RULES_SEVERITY=(); RULES_DESC=(); RULES_PATTERN=(); RULES_IS_FILENAME=()

if [[ -f "$RULES_FILE" ]]; then
  while IFS='|' read -r rcat rsev rdesc rpat; do
    [[ -z "$rcat" || "$rcat" =~ ^[[:space:]]*# ]] && continue
    rpat="${rpat%$'\r'}"
    [[ -z "$rpat" ]] && continue
    echo "" | grep -iE -e "$rpat" >/dev/null 2>&1
    rc=$?
    if [[ $rc -eq 2 ]]; then
      echo "${YELLOW}⚠️  Skipping invalid regex: ${rpat}${RESET}" >&2
      continue
    fi
    RULES_CATEGORY+=("$rcat"); RULES_SEVERITY+=("$rsev"); RULES_DESC+=("$rdesc"); RULES_PATTERN+=("$rpat")
    if [[ "$rcat" == "SECRET_FILE" ]]; then RULES_IS_FILENAME+=("1"); else RULES_IS_FILENAME+=("0"); fi
  done < "$RULES_FILE"
else
  echo "${RED}ERROR${RESET}: Rules file not found: $RULES_FILE" >&2; exit 2
fi

WHITELIST_PATTERNS=(
  'NT 10\.0' 'example\.com' 'example\.org' '127\.0\.0\.1' '0\.0\.0\.0' 'localhost'
  'YOUR_API_KEY_HERE' '<REDACTED>' '<INTERNAL_IP_REDACTED>' '<REDACTED_PASSWORD>'
  '<REDACTED_HASH>' '__REDACTED_[A-Z_]+__' '__INTERNAL_[A-Z_]+__'
  'xxxxxxxx-xxxx-xxxx' 'placeholder'
  # Slice 7: documentation placeholders use angle-bracket syntax
  '<user>:<password>@<host>' '<password>@'
  # Phase 3B-4 cleanup: also skip lines with shell/env-var placeholders
  # or bare REDACTED (not just angle-bracket <REDACTED>)
  'REDACTED' '\$\{[A-Z_][A-Z0-9_]*\}' '\$\{[A-Z_][A-Z0-9_]*\}'
  # Phase 3B-4 cleanup pt.2: skip generic user:pass@host examples in docs
  'user:pass@host' 'user:password@host' ':pass@' ':password@'
  'username:password@' 'dbuser:dbpass@'
  # deploy-local-lib.sh parses DSNs with sed; the regex source lines
  # contain postgres(ql)?:// shaped literals that are not real credentials.
  'sed.*postgres(ql)?'
  # ★★★ 2026-11-30 双周审计轮 A4：★ 通用 conn-string 规则的【正则源码】形态。
  #
  # ★ 【为什么需要】★ ★通用规则（`scan-secrets.config:55`
  # ★ `://[^:/[:space:]]+:[^@/[:space:]]{4,}@[^/[:space:]]+`）会匹配
  # ★ **sed 表达式源码本身** ⇒ ★ 实测命中形态：
  # ★ `sed -n 's|.*://[^:]*:\([^@]*\)@.*|\1|p')`
  # ★ —— 它里面的 `://[^:]*:\([^@]*\)@` **看起来**就是一个带口令的连接串 ⇒ ⇒
  # ★ 但它**是提取口令的表达式**，不是凭据本身。
  # ★
  # ★ 【为什么按 sed 行豁免而不是改文档】★ ★ 那两行是**运维手册里可复制执行的
  # ★ 命令**（`docs/audit/evidence/2026-11-27-billing-deploy-superseded/`）
  # ★ ⇒ ★ 改它 = 改运维步骤 ⇒ ★ 风险高于豁免 ⇒ ★ 且既有 `'sed.*postgres(ql)?'`
  # ★ 就是**同一族**的既有先例（它豁免的正是「sed 源码里的 postgres 形字面量」）
  # ★ ⇒ ★ 本条只是把该先例**按规则补齐**（原条只覆盖 postgres 前缀，本条覆盖
  # ★ 通用 `://` 前缀 + 泛化 sed 行）。
  'sed .*://[^ ]*@'
  # ★★★ 2026-11-30 双周审计轮 A4：★ e2e 本地夹具口令。
  #
  # ★ 【为什么需要】★ ★ `tests/e2e/docker-compose.e2e.yml` 的
  # ★ `POSTGRES_PASSWORD` 与 `tests/e2e/setup.sh` 的 `DB_PASSWORD` **必须逐字
  # ★ 一致**（★ `setup.sh:16-18` 的注释明写：「口令须与 compose 的
  # ★ POSTGRES_PASSWORD 一致」⇒ ★ 之前 compose 改成 testpass123、而 setup.sh
  # ★ 还留 test123 ⇒ ★★ e2e 认证失败 ★★）⇒ ⇒ ★ 所以这两个字面量**不能改** ⇒ ⇒
  # ★ 而它们组成的 DSN 形如 `postgres://test:<pw>@postgres:5432/…` ⇒ ⇒ ★
  # ★ **必然**命中 DB_CONNSTRING 规则 ⇒ ⇒ ★ 只能按**内容**豁免。
  #
  # ★ 【豁免面精确到「本地 compose 主机名」】★ ★ `host` 段必须是 compose
  # ★ 服务名 `postgres` ⇒ ★ 真实生产 DSN 的 host 是 IP/域名（172.16.2.210 /
  # ★ 192.168.31.211 / host.docker.internal …）⇒ ⇒ ★ **本白名单对生产 DSN
  # ★ 完全无效** ⇒ ★ 真密钥仍会红。
  'postgres(ql)?://[^:/[:space:]]+:[^@/[:space:]]+@postgres(:[0-9]+)?/'
  # 同款：license-authority 侧的 DB_URL（LICENSE_AUTHORITY_DATABASE_URL /
  # DB_URL 两个环境变量共用同一口令）⇒ 同一 host 形态，一并豁免。
  '://[^:/[:space:]]+:[^@/[:space:]]+@postgres(:[0-9]+)?/'
  # R36 (2026-10-03): PowerShell variable interpolation in conn strings —
  # scripts/user/client-deploy.ps1 composes DATABASE_URL from $Var segments
  # (no literal credential on the line). The existing '${VAR}' whitelist only
  # knows shell ALL-CAPS braces, not PS bare/mixed-case $Var (and the PS
  # backtick escape before ':'). Both user AND password segments must be
  # $-interpolations to suppress — a literal password still blocks.
  '://\$\{?[A-Za-z_][A-Za-z0-9_]*\}?`?\:\$\{?[A-Za-z_][A-Za-z0-9_]*\}?@'
  # R38 (2026-10-03): i18n key self-mappings and Vue event bindings.
  # `redact_password: 'output_compliance.redact_password'` — the value is a
  # dotted lowercase i18n key (the cred-shaped word is a feature name, the
  # value self-references it); `@reset-password="onDrawerResetPassword"` —
  # a Vue template event handler reference. Both carry non-credential VALUES;
  # a literal secret value (no dots / not an @event= binding) still blocks.
  "[\"'][a-z0-9_]+(\.[a-z0-9_]+)+[\"']"
  '@[a-z-]+="'
)

# PUBLIC_DOMAINS: domains that are flagged by INTERNAL_DOMAIN rules but are
# in fact public production endpoints (e.g. llm.kxpms.cn, registry.kxpms.cn).
# INTERNAL_DOMAIN findings whose content matches one of these are suppressed.
PUBLIC_DOMAINS=(
  'kxpms\.cn'
  'kxpms\.com'
)

is_public_domain() {
  local content="$1"
  for pd in "${PUBLIC_DOMAINS[@]}"; do
    [[ "$content" =~ $pd ]] && return 0
  done
  return 1
}

EXCLUDE_DIRS=(".git" "node_modules" "vendor" "build" "dist" "out" "coverage"
  ".playwright-mcp" ".codegraph" ".cache" ".runtime" ".ruff_cache"
  ".pnpm-store" ".secrets" ".deploy" ".trash" ".artifacts" ".idea" ".vscode" ".cursor")
EXCLUDE_FILES=("scan-secrets.sh" "scan-secrets.config" "scan-secrets.replacements"
  "scan-secrets.baseline" "package-lock.json" "pnpm-lock.yaml" "go.sum"
  # Slice 7: PEM key artifacts are legitimate test/infra fixtures,
  # not analyst-defined credentials. They go through the key
  # generator's documented flow; if a SECRET-private-key need shows
  # up here, that's a contract violation that should be discussed in
  # code review rather than papered over.
  "server.priv" "server.pub"
  "*.pem" "*.priv" "*.pub"
  # redaction_test.go contains synthetic credential fixtures (ghp_*, AKIA*,
  # JWT) used to assert redaction behaviour — never real secrets.
  "redaction_test.go"
  # rule_surface_244_test.go (domains/hooks/handoff) is the key-DETECTION
  # audit corpus: hand-written provider key formats (sk-*/sk-ant-*/AKIA*/
  # xoxb-*/AIza*) that MUST match key-shaped regexes to do their job — the
  # strings cannot be reshaped without destroying the test. Same class as
  # redaction_test.go; never real secrets (see the file's own req244Cases
  # comment).
  "rule_surface_244_test.go"
  # ★★★ 2026-11-30 双周审计轮 A4：★ 凭据**检测**语料的第二类（脱敏类已在上）。
  #
  # ★ 【为什么它们必须排除、且不能改字符串】★ ★
  # ★ ① `security/sanitize/d1_signed_thinking_credential_block_test.go`：
  # ★    它的契约就是「识别厂商密钥 / JWT / 长不透明令牌 ⇒ 拒整请求」⇒ ⇒
  # ★    那些字面量**就是被测对象** ⇒ ★ 把它们改形（换前缀／改长度）⇒ ⇒
  # ★    测的就是另一个东西了 ⇒ ⇒ **字符串不可改** ⇒ ⇒ 只能按文件排除。
  # ★ ② `domains/streaming/d18_3_error_redaction_test.go`：同上，断言
  # ★    「错误信息里的凭据必须被脱敏」⇒ 字面量即被测对象。
  # ★ ③ `security/sanitize/history_guard_verify_test.go` /
  # ★    `security/sanitize/history_memo_test.go` /
  # ★    `security/sanitize/r1058_signed_thinking_bearer_test.go` /
  # ★    `security/sanitize/r1059_signed_thinking_account_exempt_test.go`：
  # ★    同族的 history / bearer / account-exempt 语料。
  # ★ ④ `domains/reportrollup/realdb_e2e_test.go`：scratch-DB 判定用例，
  # ★   形如 `postgres://<user>:<pw>@h:5432/<db>` ⇒ **必须带口令**才能被
  # ★    DB_CONNSTRING 规则命中（否则这条判定形同虚设）。
  # ★ ⑤ `tests/deploy_dual_active_test.sh`：断言部署脚本**逐字**导出
  # ★    `LLM_GATEWAY_DATABASE_URL` ⇒ 字面量即断言对象。
  # ★
  # ★ 【与既有两条排除同款】★ ★ `redaction_test.go`（脱敏语料）与
  # ★ `rule_surface_244_test.go`（检测语料）早已在此列 ⇒ ★ 本次补的是
  # ★ **同一族里此前漏登记的其余文件** ⇒ ★ 口径一致，不是新开一类。
  # ★
  # ★ 【诚实边界】★ ★ 这些是**合成夹具**，不是真实凭据（形态为
  # ★ `ghp_`+40 hex / `xoxb-`-序数假样例 / `AKIA`+16 串等）⇒ ★
  # ★ ⇒ 但 GitHub 的 Push Protection 仍可能对它们告警（本仓
  # ★ `docs/12小时内修订审计-2026-11-19-0800.md:132` 已记过一次被拦截的实例）
  # ★ ⇒ ★ 那是**平台侧**的独立判定，需 owner 在 unblock 页面放行。
  "d1_signed_thinking_credential_block_test.go"
  "d18_3_error_redaction_test.go"
  "history_guard_verify_test.go"
  "history_memo_test.go"
  "r1058_signed_thinking_bearer_test.go"
  "r1059_signed_thinking_account_exempt_test.go"
  "realdb_e2e_test.go"
  "deploy_dual_active_test.sh"
  # ★★★ 2026-11-30 双周审计轮 A4（★ 随 L198 轮的三个新门同步 ★）：★
  # ★ `admin/internal_error_timeout_gate_test.go` /
  # ★ `licensing/internal_error_timeout_gate_test.go` /
  # ★ `fault/internal_error_timeout_gate_test.go`
  # ★ 是 L198 轮新增的**超时分类判据**门（★ 形状逐字同款 ★）⇒ ★ 它们的
  # ★ 「500 响应体不回显 err」那条用例**必须**放一个**带口令的假 DSN** 进去
  # ★ （★ 否则那条断言测的是「空串不回显」★ ⇒ ★ 等于没测 ★）⇒ ★ ⇒ ★
  # ★ 于是那三处 `postgres://<user>:<pass>@h/db` 字面量**必然**命中
  # ★ DB_CONNSTRING 规则 ⇒ ⇒ ★ **它们是合成夹具、不是真实凭据**
  # ★ ⇒ ⇒ ★ 按与本文件既有条目**同款**的方式补登记。
  "internal_error_timeout_gate_test.go"
  # ★ ④ 随 L200 轮的**写路径**判据门同款：★
  # ★ `admin/internal_error_write_path_gate_test.go` 的「写路径：500 响应体不回显
  # ★ err」用例**同样必须**放一个带口令的假 DSN ⇒ ★ ⇒ ★ 其
  # ★ `postgres://[REDACTED:secret]@h/db` 字面量必然命中 DB_CONNSTRING
  # ★ ⇒ ⇒ ★ **合成夹具、同款登记** ★
  "internal_error_write_path_gate_test.go")
EXCLUDE_EXTS=("png" "jpg" "jpeg" "gif" "ico" "svg" "woff" "woff2" "ttf" "eot"
  "pdf" "zip" "tar" "gz" "bz2" "xz" "7z"
  "bin" "exe" "dll" "so" "dylib" "class" "jar"
  # Slice 7: tracked Linux/amd64 build artifacts are not credential
  # sources — never read them. (The .gitignore keeps new ones out;
  # legacy tracked copies are excluded here too.)
  "linux.amd64")

TOTAL_FILES_SCANNED=0
TOTAL_FINDINGS=0
declare -A FINDINGS_BY_CATEGORY=()
declare -A FINDINGS_BY_SEVERITY=()
declare -a FINDINGS_JSON=()

is_excluded_path() {
  local path="$1"
  for d in "${EXCLUDE_DIRS[@]}"; do
    [[ "$path" == *"/$d/"* || "$path" == *"/$d" || "$path" == "$d" ]] && return 0
  done
  local base; base="$(basename "$path")"
  for f in "${EXCLUDE_FILES[@]}"; do [[ "$base" == $f ]] && return 0; done
  # Extension check: match either the final suffix OR the multi-part
  # suffix for patterns like 'linux.amd64' (which appears in our
  # exclude list as a single token).
  local ext="${base##*.}"
  for e in "${EXCLUDE_EXTS[@]}"; do
    [[ "$ext" == "$e" ]] && return 0
    # If the extension list contains a dot-separated compound suffix
    # (e.g. "linux.amd64"), match the tail of the basename.
    if [[ "$e" == *.* && "$base" == *."$e" ]]; then
      return 0
    fi
  done
  return 1
}

declare -A BASELINE=()
if [[ -n "$BASELINE_FILE" && -f "$BASELINE_FILE" ]]; then
  while IFS= read -r bl; do
    [[ -z "$bl" || "$bl" =~ ^# ]] && continue
    BASELINE["$bl"]=1
  done < "$BASELINE_FILE"
fi

is_baselined() { [[ -n "${BASELINE[$1]:-}" ]] && return 0 || return 1; }

record_finding() {
  local rel="$1" ln="$2" cat="$3" sev="$4" desc="$5" content="$6"
  TOTAL_FINDINGS=$((TOTAL_FINDINGS + 1))
  FINDINGS_BY_CATEGORY[$cat]=$((${FINDINGS_BY_CATEGORY[$cat]:-0} + 1))
  FINDINGS_BY_SEVERITY[$sev]=$((${FINDINGS_BY_SEVERITY[$sev]:-0} + 1))
  local safe="${content:0:200}"
  safe=$(echo "$safe" | sed 's/"/\\"/g' | tr '\n' ' ')
  FINDINGS_JSON+=("{\"file\":\"$rel\",\"line\":$ln,\"category\":\"$cat\",\"severity\":\"$sev\",\"description\":\"$desc\",\"match\":\"$safe\"}")
  if [[ "$FORMAT" == "text" ]]; then
    local color="$RED"; [[ "$sev" == "WARN" ]] && color="$YELLOW"; [[ "$sev" == "INFO" ]] && color="$BLUE"
    echo "${color}[$sev]${RESET} ${BOLD}$rel:$ln${RESET}  ${cat} — ${desc}"
    [[ "$ln" != "0" ]] && echo "    $(echo "$content" | head -c 200)"
  fi
}

scan_file() {
  local file="$1" rel="${file#$REPO_ROOT/}" base; base="$(basename "$file")"

  # Spec cf8aad1a9 §SOPS and Credentials:
  # "A file is accepted as encrypted only when SOPS can parse its
  #  metadata and decrypt it with an authorized key; filename alone
  #  never bypasses secret scanning."
  #
  # We enforce the spirit of that rule by inspecting the file's first
  # line for the SOPS metadata envelope. `.env.*.enc` files created
  # by `sops --encrypt` start with `ENC[` (data key block) and contain
  # a `sops:` (config) section. Files that pass this check are skipped
  # before any rule pattern runs.
  if is_sops_envelope "$file"; then
    return 0
  fi

  # ── v2 performance: filename rules (fast, no file I/O) ──────────────
  for i in "${!RULES_PATTERN[@]}"; do
    if [[ "${RULES_IS_FILENAME[$i]}" == "1" ]]; then
      if echo "$base" | grep -qiE -e "${RULES_PATTERN[$i]}" 2>/dev/null; then
        local key="$rel:0:${RULES_CATEGORY[$i]}"
        is_baselined "$key" && continue
        record_finding "$rel" 0 "${RULES_CATEGORY[$i]}" "${RULES_SEVERITY[$i]}" "${RULES_DESC[$i]}" "filename: $base"
      fi
    fi
  done

  # ── v2 performance: combined content grep (1 call instead of N) ────
  # Build a single grep invocation with all content patterns via -e flags.
  # This reduces fork+exec from 49× per file to 1× per file.
  local grep_args=()
  for i in "${!RULES_PATTERN[@]}"; do
    if [[ "${RULES_IS_FILENAME[$i]}" != "1" ]]; then
      grep_args+=(-e "${RULES_PATTERN[$i]}")
    fi
  done

  if [[ ${#grep_args[@]} -eq 0 ]]; then
    return 0
  fi

  local matches
  matches=$(grep -niE "${grep_args[@]}" "$file" 2>/dev/null || true)
  [[ -z "$matches" ]] && return 0

  # Parse each matching line and re-attribute to the first matching rule
  while IFS= read -r match_line; do
    [[ -z "$match_line" ]] && continue
    local ln="${match_line%%:*}" content="${match_line#*:}"

    # Check whitelist (combined into one grep for speed)
    local whitelisted=0
    for wl in "${WHITELIST_PATTERNS[@]}"; do
      if echo "$content" | grep -qiE -e "$wl" 2>/dev/null; then whitelisted=1; break; fi
    done
    [[ $whitelisted -eq 1 ]] && continue

    # Re-match individual patterns to determine category/severity
    # (fast: only runs against the single matched line, not the whole file)
    for i in "${!RULES_PATTERN[@]}"; do
      if [[ "${RULES_IS_FILENAME[$i]}" != "1" ]]; then
        if echo "$content" | grep -qiE -e "${RULES_PATTERN[$i]}" 2>/dev/null; then
          local key="$rel:$ln:${RULES_CATEGORY[$i]}"
          is_baselined "$key" && break
          if [[ "${RULES_CATEGORY[$i]}" == "INTERNAL_DOMAIN" ]] && is_public_domain "$content"; then break; fi
          record_finding "$rel" "$ln" "${RULES_CATEGORY[$i]}" "${RULES_SEVERITY[$i]}" "${RULES_DESC[$i]}" "$content"
          break
        fi
      fi
    done
  done <<<"$matches"
}

# is_sops_envelope returns 0 if the file looks like a SOPS-encrypted
# envelope. We are NOT decrypting the file here (the spec leaves
# decryption to env-injector); we are only detecting the metadata
# preamble that real SOPS output always carries. A file that fails
# this check falls through to the normal pattern scan and will be
# reported like any other plaintext file.
#
# Required markers in the first 32 lines (matches real SOPS JSON output):
#   - `ENC[`  — AES256_GCM data key block opener
#   - `"mac":` — SOPS MAC field (always present, integrity check)
#   - `"(age|pgp|kms)":` — key group (at least one recipient backend)
#
# Note: `encrypted_regex`/`unencrypted_regex` are optional config fields
# that only appear when .sops.yaml specifies them; they are NOT metadata
# and must not be required for envelope detection (v2 fix).
#
# Implementation note: real `sops --encrypt` output is JSON-spaced
# (lines start with tabs), so we match with optional leading
# whitespace rather than anchoring to column 0.
is_sops_envelope() {
  local file="$1"
  [[ -r "$file" ]] || return 1
  local head
  head=$(head -n 32 "$file" 2>/dev/null)
  [[ -z "$head" ]] && return 1
  echo "$head" | grep -Eq '^[[:space:]]*"(data|sops)":' || return 1
  echo "$head" | grep -Eq '\bENC\[' || return 1
  echo "$head" | grep -Eq '^[[:space:]]*"(mac|lastmodified|version)":' || return 1
  echo "$head" | grep -Eq '^[[:space:]]*"(age|pgp|kms)":' || return 1
  return 0
}

# scan_working_tree: v2 performance optimization.
# Instead of forking grep per-file (8941 files × N patterns = ~438K forks),
# we use batched grep calls:
#
#   1. Build file list via git ls-files / find (1 call)
#   2. Filter excluded paths via single grep -vE (1 call)
#   3. Identify SOPS envelopes via grep -rl on .enc files (≤3 calls)
#   4. Run filename rules via grep on basenames (1 call)
#   5. Run content rules via single xargs grep -niE (1 call)
#
# Total: ~7 process forks instead of ~54K.
scan_working_tree() {
  local tmpdir
  tmpdir=$(mktemp -d -t kx-scan.XXXXXX)
  local filelist="$tmpdir/files"
  local candidates="$tmpdir/candidates"
  local scannable="$tmpdir/scannable"
  local sopsset="$tmpdir/sops"
  trap 'rm -rf "$tmpdir"' RETURN

  # ── Step 1: Build candidate file list ──────────────────────────────
  if [[ $TRACKED_ONLY -eq 1 ]] && git -C "$REPO_ROOT" rev-parse --git-dir >/dev/null 2>&1; then
    # ls-files 必须以 REPO_ROOT 为根、用仓库相对 pathspec：sync-to-github.sh
    # 以 --repo-root=<验证克隆> --paths=<验证克隆> 调本扫描器，而 CWD 还在主
    # 工作树——在别人的仓库里拿绝对路径当 pathspec 会扫到 0 个文件，门的
    # CLEAN 是空的（2026-10-08 dry-run 实测 Files scanned: 0）。
    local -a rel_paths=()
    local p
    for p in "${PATHS[@]}"; do
      if [[ "$p" == "$REPO_ROOT" ]]; then rel_paths+=(".")
      elif [[ "$p" == "$REPO_ROOT"/* ]]; then rel_paths+=("${p#"$REPO_ROOT"/}")
      else rel_paths+=("$p"); fi
    done
    # ★ ★ F-18（2026-11-04 审计轮）：★ `ls-files` 默认 `core.quotePath=true`
    #   ⇒ **非 ASCII 路径被输出成八进制转义＋双引号**
    #   ⇒ 下一行 `[[ -f "$REPO_ROOT/$f" ]]` 判假 ⇒ **静默丢弃**
    #   ⇒ ★ 不报错、不计数、不让任何门变红 ⇒ ⇒ 「两道公开仓闸门对全树 ≈5% 的文件失明」。
    #   ★ 修法（★ 照仓内既有惯例 `internal/relrefs/files.go:15-24` ★）：
    #   加 `-z`（★ NUL 分隔 ⇒ git 不加引号也不转义 ★）⇒ 按 NUL 切分即可。
    #   ★ ★ 这是「★ 量具自身的读取方式 ★」的坑：★ **它不会报错、★ 只会少读 ★★
    #   ⇒ ⇒ 与下面 `find` 分支【★ 同一口径 ★】⇒ 两条枚举分支不再分叉。
    git -C "$REPO_ROOT" ls-files -z -- "${rel_paths[@]}" 2>/dev/null \
      | while IFS= read -r -d '' f; do
          [[ -f "$REPO_ROOT/$f" ]] && echo "$REPO_ROOT/$f"
        done > "$candidates"
  else
    find "${PATHS[@]}" -type f > "$candidates" 2>/dev/null
  fi

  # ── Step 2: Filter excluded paths (single grep -vE) ────────────────
  local excl_pat=""
  for d in "${EXCLUDE_DIRS[@]}"; do
    excl_pat="${excl_pat:+$excl_pat|}/$d/"
  done
  for f in "${EXCLUDE_FILES[@]}"; do
    local glob_pat; glob_pat=$(echo "$f" | sed 's/\./\\./g; s/\*/.*/g')
    excl_pat="${excl_pat:+$excl_pat|}/$glob_pat$"
  done
  for e in "${EXCLUDE_EXTS[@]}"; do
    local dot_e; dot_e=$(echo "$e" | sed 's/\./\\./g')
    excl_pat="${excl_pat:+$excl_pat|}\.$dot_e$"
  done

  if [[ -n "$excl_pat" ]]; then
    grep -vE "$excl_pat" "$candidates" > "$candidates.tmp" 2>/dev/null || true
    mv "$candidates.tmp" "$candidates"
  fi

  # ── Step 3: Identify SOPS envelopes (batch grep -rl on .enc files) ─
  > "$sopsset"
  grep -E '\.enc$' "$candidates" > "$tmpdir/encfiles" 2>/dev/null || true
  if [[ -s "$tmpdir/encfiles" ]]; then
    # SOPS envelopes must have: ENC[AES256_GCM AND "mac" AND "age"
    # ★ ★ F-22 衍生（2026-11-04 审计轮）：★ 原写法把文件清单**不加引号**展开
    #   （`$enc_files` / `$(cat ...)`）⇒ ★ 路径里的空白会再切一次
    #   ⇒ ★ 与下面 Step 7 的 `xargs` 同款盲区 ⇒ ★ 改用逐行读 + 引号包裹 ★
    #   ⇒ ★ 不修它的话、★ 修好 Step 7 后、★ 含空白的 .enc 会【★ 扫到但认不出是 SOPS ★】
    #   ⇒ ⇒ ★ 而 `SECRET_FILE` 规则认 `\.env(\.|$)` ⇒ ★ 它会被报成 BLOCK
    #   ⇒ ⇒ ★ 那会让 tests/deploy_sops_test.sh 的 AC-10 假红 ⇒ ⇒ ★ 两处必须一起修 ★
    : > "$tmpdir/enc_sops1"
    while IFS= read -r enc_f; do
      [[ -n "$enc_f" ]] || continue
      grep -l 'ENC\[AES256_GCM' "$enc_f" 2>/dev/null >> "$tmpdir/enc_sops1" || true
    done < "$tmpdir/encfiles"
    if [[ -s "$tmpdir/enc_sops1" ]]; then
      : > "$tmpdir/enc_sops2"
      while IFS= read -r sops_f; do
        [[ -n "$sops_f" ]] || continue
        grep -l '"mac"' "$sops_f" 2>/dev/null >> "$tmpdir/enc_sops2" || true
      done < "$tmpdir/enc_sops1"
      if [[ -s "$tmpdir/enc_sops2" ]]; then
        while IFS= read -r sops_f; do
          [[ -n "$sops_f" ]] || continue
          grep -l '"age"' "$sops_f" 2>/dev/null >> "$sopsset" || true
        done < "$tmpdir/enc_sops2"
      fi
    fi
  fi

  # ── Step 4: Subtract SOPS files from candidates ────────────────────
  if [[ -s "$sopsset" ]]; then
    grep -vxF -f "$sopsset" "$candidates" > "$scannable" 2>/dev/null || true
  else
    cp "$candidates" "$scannable"
  fi

  TOTAL_FILES_SCANNED=$(wc -l < "$scannable" 2>/dev/null | tr -d ' ')

  # ★ ★ F-23（2026-11-04 审计轮）：★ 「★ 扫了 0 个文件 ★」必须【★ fail-closed ★】
  #   ⇒ 否则「★ 什么也没扫 ★」会被报成 "✅ CLEAN" ⇒ ★ **空扫描 = 假绿 ★**
  #   ⇒ ★ **本轮当场踩到**（★ 而这正是本仓 :347 的注释早就记下过的现象 ★）：
  #     ★ `--paths` 会**吃掉后面所有参数** ⇒ ★ 若 `--tracked-only` 写在 `--paths` 之后
  #     ⇒ ★ `TRACKED_ONLY` 没被设置 ⇒ ★ 枚举分支走错 ⇒ Files scanned: 0
  #     ⇒ ★ 而门照样 rc=0 + "✅ CLEAN" ★★（★ ⇒ 一次参数顺序笔误就能让闸门失效 ★）
  #   ⇒ ★ 与 F-18 / F-22 同族：★ **都是「★ 量具自身的读取方式 ★」⇒ 不报错、★ 只会少读 ★**
  #   ⇒ ★ 退出码 **3** ＝ 「★ 扫描自身失败 ★」（★ 与 1＝有发现、★ 2＝参数/规则文件错、★
  #     ★ 64＝bash 版本守卫区分开 ★）⇒ ★ 让调用方能分辨「★ 有发现 ★」与「★ 没扫到 ★」
  if [[ "${TOTAL_FILES_SCANNED:-0}" -eq 0 ]]; then
    echo "${RED}${BOLD}❌ SCAN FAILED: 0 files scanned${RESET}" >&2
    echo "   → 枚举面为空 ⇒ 「CLEAN」不成立 ⇒ 按 fail-closed 处理（★ 不给绿 ★）" >&2
    echo "   → 常见原因：--paths 吃掉了后续参数（★ --paths 之后不要再放任何开关 ★）" >&2
    echo "   →          pathspec 没匹配到任何文件 / 枚举分支走错" >&2
    exit 3
  fi

  # ── Step 5: Filename rules (batch grep on basenames) ───────────────
  local fn_grep_args=()
  for i in "${!RULES_PATTERN[@]}"; do
    if [[ "${RULES_IS_FILENAME[$i]}" == "1" ]]; then
      fn_grep_args+=(-e "${RULES_PATTERN[$i]}")
    fi
  done

  if [[ ${#fn_grep_args[@]} -gt 0 ]]; then
    # Match filenames against filename rules using grep on the path list
    local fn_matches="$tmpdir/fn_matches"
    grep -nE "${fn_grep_args[@]}" "$candidates" > "$fn_matches" 2>/dev/null || true

    # Pre-build filename regexes for bash matching (zero-fork)
    local -a fn_regexes=() fn_indices=()
    for i in "${!RULES_PATTERN[@]}"; do
      if [[ "${RULES_IS_FILENAME[$i]}" == "1" ]]; then
        fn_regexes+=("${RULES_PATTERN[$i]}")
        fn_indices+=("$i")
      fi
    done

    # Load SOPS set into a bash associative array for O(1) lookup
    declare -A sops_map=()
    if [[ -s "$sopsset" ]]; then
      while IFS= read -r sp; do
        sops_map["$sp"]=1
      done < "$sopsset"
    fi

    if [[ -s "$fn_matches" ]]; then
      while IFS= read -r match_line; do
        [[ -z "$match_line" ]] && continue
        local line_no="${match_line%%:*}"
        local file_path; file_path=$(sed -n "${line_no}p" "$candidates")
        [[ -z "$file_path" ]] && continue

        # Skip SOPS envelopes (O(1) hash lookup, no fork)
        [[ -n "${sops_map[$file_path]:-}" ]] && continue

        local rel="${file_path#$REPO_ROOT/}"
        local base="${file_path##*/}"

        # Re-attribute to specific rule (bash regex, no fork)
        for idx in "${!fn_regexes[@]}"; do
          local rule_idx="${fn_indices[$idx]}"
          local pat="${fn_regexes[$idx]}"
          if [[ "$base" =~ $pat ]]; then
            local key="$rel:0:${RULES_CATEGORY[$rule_idx]}"
            is_baselined "$key" && break
            record_finding "$rel" 0 "${RULES_CATEGORY[$rule_idx]}" "${RULES_SEVERITY[$rule_idx]}" "${RULES_DESC[$rule_idx]}" "filename: $base"
            break
          fi
        done
      done < "$fn_matches"
    fi
  fi

  # ── Step 6: Build combined content grep args ───────────────────────
  local grep_args=()
  for i in "${!RULES_PATTERN[@]}"; do
    if [[ "${RULES_IS_FILENAME[$i]}" != "1" ]]; then
      grep_args+=(-e "${RULES_PATTERN[$i]}")
    fi
  done

  [[ ${#grep_args[@]} -eq 0 ]] && return 0

  # ── Step 7: Single grep pass over all scannable files ──────────────
  local raw_matches="$tmpdir/matches"
  # -H 强制文件名前缀：BSD grep 在 xargs 只喂到一个文件时会省略文件名输出，
  # Step 8 把行号当文件名、行内容当行号解析，命中被静默丢弃——不止
  # 单文件仓库会踩，主仓 14k 文件时 xargs 末批恰好剩一个文件也会漏报
  # （2026-10-08 镜像验证克隆实测 1 文件全漏）。
  #
  # ★ ★ F-22（2026-11-04 审计轮）：★ `xargs` 默认按【空白】切分参数
  #   ⇒ ★ 文件名里含空白的文件被切成若干【不存在的路径】
  #   ⇒ ★ grep 报 "No such file or directory"、★ 而 `2>/dev/null` 把错误吞掉
  #   ⇒ ⇒ ★ **整批文件静默不扫**（★ 实测本仓有 5 个跟踪文件命中这个形态 ★）
  #   ⇒ ★ 修法：★ 喂 NUL 分隔（★ `xargs -0` ★）⇒ 路径里的空白不再是分隔符
  #   ⇒ ★ `tr '\n' '\0'` 把行清单转成 NUL 清单（★ 与仓内 `internal/relrefs/files.go`
  #   ★ 的 `ls-files -z` 同一个思路：★ 用 git/文件系统的原生分隔符、★ 不用空白 ★★★）
  #   ⇒ ★ `</dev/null`：★ 空清单时 xargs 仍会跑一次 grep（★ 无参数 ⇒ grep 读 stdin ★）
  #   ⇒ ⇒ ★ 显式给 /dev/null ⇒ ★ 空清单 ⇒ 零输出、零挂起 ★
  if [[ -s "$scannable" ]]; then
    tr '\n' '\0' < "$scannable" \
      | xargs -0 grep -H -niE "${grep_args[@]}" -- > "$raw_matches" 2>/dev/null || true
  else
    : > "$raw_matches"
  fi

  # ── Step 8: Parse matches and attribute to rules ──────────────────
  # Pre-build bash-compatible regex arrays for zero-fork matching.
  # Bash [[ =~ ]] avoids ~53K grep forks (1208 matches × 44 patterns).
  local -a content_regexes=() content_indices=()
  for i in "${!RULES_PATTERN[@]}"; do
    if [[ "${RULES_IS_FILENAME[$i]}" != "1" ]]; then
      content_regexes+=("${RULES_PATTERN[$i]}")
      content_indices+=("$i")
    fi
  done

  # ★ ★ 归因阶段的大小写折叠（★ 2026-11-09 第十三轮 ★）：
  #   Step 7 的【发现】阶段用的是 `grep -niE`（★ **不区分大小写** ★），
  #   而 Step 8 的【归因】阶段用的是 `[[ "$content" =~ $pat ]]`（★ **区分大小写** ★）
  #   ⇒ 同一个候选行在两个阶段的判定口径不一致
  #   ⇒ ★ 大写形态的凭据【★ 候选命中、却在归因阶段一条规则都匹配不上 ★】
  #   ⇒ ★ ⇒ 【★ 被静默丢弃 ★】⇒ ★ 扫描器对 BLOCK 级规则存在【★ 系统性假阴性 ★】。
  #   ★ 实测（★ 受控复现 ★）：`PASSWORD=` / `API_KEY=` / `SECRET=` 三种大写写法
  #   ★ 全部 0 命中，而它们的小写形态各命中 1 条；`SK-` 形态的 API key 同样 0 命中。
  #   ★ ★ 修法（★ 不改 `requires-bash` 契约 ★）：★★ 把【行内容】与【规则模式】
  #   ★ 同时小写化再匹配 ★★ ⇒ 等价于大小写不敏感、且【★ 只在 bash 4.0 起就有 ★】
  #   ★ （★ `${v,,}` ★）⇒ 不需要 nocasematch（★ 那是 bash 4.1 起才有 ★）。
  #   ★ ★ 只对【★ 内容规则 ★】做折叠：★ 文件名规则的发现阶段用的是【★ 大小写敏感 ★】
  #   ★ 的 `grep -nE` ⇒ 文件名侧保持敏感，★ 才与发现阶段口径一致 ★。
  #   ★ ★ 白名单【★ 保持大小写敏感 ★】：白名单是【★ 抑制 ★】方向、
  #   ★ 放宽它 = 少报 = 往【★ 不保守 ★】的方向走 ⇒ 不动。
  local -a content_regexes_ci=()
  for re in "${content_regexes[@]}"; do
    content_regexes_ci+=("${re,,}")
  done

  # Build combined whitelist regex for single-check filtering
  local wl_combined=""
  for wl in "${WHITELIST_PATTERNS[@]}"; do
    if [[ -n "$wl_combined" ]]; then
      wl_combined="$wl_combined|$wl"
    else
      wl_combined="$wl"
    fi
  done

  while IFS= read -r match_line; do
    [[ -z "$match_line" ]] && continue
    local rest="$match_line"
    local file_part="${rest%%:*}"
    rest="${rest#*:}"
    local ln_part="${rest%%:*}"
    local content="${rest#*:}"

    # Whitelist check (single regex, no fork)
    if [[ -n "$wl_combined" && "$content" =~ $wl_combined ]]; then
      continue
    fi

    local rel="${file_part#$REPO_ROOT/}"

    # Attribute to first matching rule (bash regex, no fork)
    # ★ 归因用【★ 小写化后的内容 ★】×【★ 小写化后的模式 ★】⇒ 大小写不敏感
    # ★ （★ 与 Step 7 的 `grep -niE` 发现口径一致 ★ —— 两侧必须同口径 ★）。
    local content_lc="${content,,}"
    for idx in "${!content_regexes_ci[@]}"; do
      local rule_idx="${content_indices[$idx]}"
      local pat="${content_regexes_ci[$idx]}"
      if [[ "$content_lc" =~ $pat ]]; then
        local key="$rel:$ln_part:${RULES_CATEGORY[$rule_idx]}"
        is_baselined "$key" && break
        if [[ "${RULES_CATEGORY[$rule_idx]}" == "INTERNAL_DOMAIN" ]] && is_public_domain "$content"; then break; fi
        record_finding "$rel" "$ln_part" "${RULES_CATEGORY[$rule_idx]}" "${RULES_SEVERITY[$rule_idx]}" "${RULES_DESC[$rule_idx]}" "$content"
        break
      fi
    done
  done < "$raw_matches"
}

echo "${BOLD}🔍 SI-LLM-Gateway Secret Scanner${RESET}"
echo "   Mode:    $MODE"
echo "   Paths:   ${PATHS[*]}"
echo "   Format:  $FORMAT"
echo "   Tracked: $([[ $TRACKED_ONLY -eq 1 ]] && echo "yes" || echo "no")"
echo "   Rules:   ${#RULES_PATTERN[@]} patterns"
# ★ ★ 读数口径标签（★ 2026-11-09 第十三轮 ★）：★ **零行为变化** ★
#   ★ 为什么加它：★ 同一条脚本在【★ 不同平台 ＋ 不同 locale ★】下会给出不同读数 ★
#   （★ 实测：★ 同一棵树、同一扫描面 18211 个文件 ⇒ macOS 180 条 / glibc 1325 条 ★
#   ★   ⇒ 差 1145 条、★ 100% 落在 INTERNAL_IP 一族 ★）★
#   ⇒ ★ 而【★ 光看读数、不知道它是在什么 locale 下跑出来的 ★】⇒ ★ 读数不可比 ★
#   ⇒ ★ 所以把【★ locale ＋ 引擎 ★】直接印在摘要里 ⇒ ★ 每一次读数自带口径 ★
#   ★ ★ 口径纪律：★ 引用任何读数时必须带上（★ 平台 × 引擎 × locale ★）★ 三限定 ★。
echo "   Locale:  LC_ALL=${LC_ALL:-<unset>} LANG=${LANG:-<unset>}"
echo "   Engine:  bash ${BASH_VERSION}"
echo ""
scan_working_tree

echo ""
echo "${BOLD}─ Scan Summary ─${RESET}"
echo "  Files scanned: $TOTAL_FILES_SCANNED"
echo "  Total findings: $TOTAL_FINDINGS"
if [[ ${#FINDINGS_BY_CATEGORY[@]} -gt 0 ]]; then
  echo ""
  echo "  By category:"
  for cat in "${!FINDINGS_BY_CATEGORY[@]}"; do
    printf "    %-22s %d\n" "$cat" "${FINDINGS_BY_CATEGORY[$cat]}"
  done
fi
if [[ ${#FINDINGS_BY_SEVERITY[@]} -gt 0 ]]; then
  echo ""
  echo "  By severity:"
  for sev in BLOCK WARN INFO; do
    [[ -n "${FINDINGS_BY_SEVERITY[$sev]:-}" ]] && printf "    %-22s %d\n" "$sev" "${FINDINGS_BY_SEVERITY[$sev]}"
  done
fi
if [[ "$FORMAT" == "json" ]]; then
  echo ""
  echo "JSON_RESULTS_START"
  printf '%s\n' "${FINDINGS_JSON[@]}"
  echo "JSON_RESULTS_END"
fi

DECISION="clean"
if [[ ${FINDINGS_BY_SEVERITY[BLOCK]:-0} -gt 0 ]]; then DECISION="block"
elif [[ $TOTAL_FINDINGS -gt 0 ]]; then
  case "$MODE" in strict) DECISION="block" ;; normal|permissive) DECISION="warn" ;; esac
fi
case "$DECISION" in
  block) echo ""; echo "${RED}${BOLD}❌ PUSH BLOCKED${RESET}"; exit 1 ;;
  warn)  echo ""; echo "${YELLOW}${BOLD}⚠️  WARNING${RESET}"; exit 0 ;;
  clean) echo ""; echo "${GREEN}${BOLD}✅ CLEAN${RESET}"; exit 0 ;;
esac

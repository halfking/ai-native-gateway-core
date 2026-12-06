#!/usr/bin/env bash
# =====================================================================
# scripts/freellm-landing-single-source_test.sh
#
# ★ 门的作用（2026-12-06 L361 轮）：
#
# ★★ 为什么要有这道门（★ 一条真缺陷的「形态」★）★★
#
#   ★ L357 轮加了启动期可见性 `cmd/gateway/freellm_visibility_init.go`
# （★ 「FreeLLM 兄弟服务落点」启动日志 ★）⇒ ★ 那是把「派生出死链」
#   ★ 从「用户点菜单静默失败」改成「启动日志一行即见」的改造 ★
#
#   ★ 而 L361 轮实测坐实：★ **那份日志自己手写了一套解析** ★
#   ★ ⇒ ★ 请求期走 `admin#siblingServiceURL`（★ 带形态校验 ★）
#   ★ ⇒ ★ 启动期走自己那份（★ 不校验、★ 不归一化 ★）
#   ★ ⇒ ★ 六种形态实测**全部分歧** ★
#   ★ ⇒ ⇒ **启动日志说的落点 ≠ 请求会去的落点** ★
#   ★ ⇒ ⇒ **这恰恰废掉了那轮改造的目的**（★ 运维看到日志以为改对了 ★）
#
# ★★ 这道门守什么（★ 架构形态不变量 ★）★★
#
#   ① 启动侧**不许**自己读 env（★ `os.Getenv` / `os.LookupEnv` ★）
#      ⇒ ⇒ 启动侧一旦自己读、★ 它就会**长得像**一套独立解析 ⇒ ⇒ 两份解析必然漂移
#   ② 启动侧**必须**消费 admin 包的单一真源（★ `admin.SiblingLandingForStartup` ★）
#   ③ 请求期与启动期**必须**指向同一个函数（★ 同构由构造保证 ★）
#      ⇒ ⇒ 而「两份手抄一致的代码」**不算**同构（★ 它只是【今天】一致 ★）
#
# ★★ 为什么这道门**不能**替代钉测（★ 说清边界 ★）★★
#
#   ★ 这道门守的是**形态**（★ 有没有两份解析 ★）
#   ★ 而「落点算得对不对」由 `cmd/gateway/freellm_visibility_init_test.go` 的
#   ★ 逐形态钉测守（★ 13 个形态 × 独立硬编码期望值 ★）
#   ★ ⇒ ★ 两者互补：★ 形态门抓「又长出第二套解析」、★ 钉测抓「真源本身算错」★
#
# ★ 负控自证：★ 变异 ①（启动侧塞回 os.Getenv）⇒ 本门当场红。
#
# 用法: bash scripts/freellm-landing-single-source_test.sh
# =====================================================================
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

STARTUP="$ROOT/cmd/gateway/freellm_visibility_init.go"
SITE_DOMAIN="$ROOT/admin/site_domain.go"
LANDING="$ROOT/admin/freellm_landing.go"

PASS=0
FAIL=0

ok()    { echo "  ✓ $1"; PASS=$((PASS+1)); }
bad()   { echo "  ✗ $1"; FAIL=$((FAIL+1)); }
head_() { echo; echo "── $1 ─────────────────────────────"; }

for f in "$STARTUP" "$SITE_DOMAIN" "$LANDING"; do
  [[ -f "$f" ]] || { echo "ERROR: 缺 $f"; exit 2; }
done

head_ "① 启动侧不许自己读 env（★ 否则它就是第二套解析 ★）"
# ★ 机器可判形式：★ 启动侧源码里**不许**出现 os.Getenv / os.LookupEnv ★
if grep -qE 'os\.(Getenv|LookupEnv)' "$STARTUP"; then
  bad "启动侧出现 os.Getenv/os.LookupEnv ⇒ 它在自己解析 env ⇒ 两份解析必然漂移"
else
  ok "启动侧不直接读 env"
fi

head_ "② 启动侧必须消费 admin 包的单一真源"
if grep -q 'admin\.SiblingLandingForStartup' "$STARTUP"; then
  ok "启动侧调用 admin.SiblingLandingForStartup"
else
  bad "启动侧未调用 admin.SiblingLandingForStartup ⇒ 落点解析不在单一真源上"
fi

head_ "③ 请求期与启动期必须指向同一个函数（★ 同构由构造保证 ★）"
# ★ 请求期的 siblingServiceURL 必须**委托**给共享函数 ★
# ★ ⇒ ⇒ 而不许它自己再写一遍两级链 ★
if grep -q 'func siblingServiceURL' "$SITE_DOMAIN"; then
  if awk '/^func siblingServiceURL\(/,/^}/' "$SITE_DOMAIN" \
      | grep -q 'SiblingLandingForStartup'; then
    ok "请求期 siblingServiceURL 委托给 SiblingLandingForStartup"
  else
    bad "请求期 siblingServiceURL 没有委托给共享函数 ⇒ 它自己写了一遍解析"
  fi
else
  bad "找不到 siblingServiceURL ⇒ 请求期路径形态变了（★ 请人工核对 ★）"
fi

head_ "④ 共享真源必须真的做形态校验（★ 不许退化成原样透传 ★）"
# ★ ★ 本项是「真源本身没牙齿」的守卫：★ 若有人把 normalizeSiblingBaseURL
# ★ 的调用删掉、★ 显式 env 就会原样成为凭据交付地址 ★
if awk '/^func SiblingLandingForStartup\(/,/^}/' "$LANDING" \
 | grep -q 'normalizeSiblingBaseURL'; then
  ok "共享真源调用了 normalizeSiblingBaseURL（★ 显式 env 过形态校验 ★）"
else
  bad "共享真源没调用 normalizeSiblingBaseURL ⇒ 显式 env 会原样透传成凭据交付地址"
fi

head_ "⑤ 共享真源必须真的做站点域归一化（★ 不许原样拼域名 ★）"
if awk '/^func SiblingLandingForStartup\(/,/^}/' "$LANDING" \
    | grep -q 'siteDomain()'; then
  ok "共享真源调用了 siteDomain()（★ 站点域经归一化 ★）"
else
  bad "共享真源没调用 siteDomain() ⇒ 站点域原样拼接（大写/端口/带 scheme 都漏）"
fi

head_ "⑥ 请求期不许保留用不到的 *http.Request 参数（★ 那会误导读者 ★）"
# ★ ★ 为什么这一项也要守 ★：
# ★   `siblingServiceURL(r *http.Request, ...)` 的 r **从未被使用**
# ★ ⇒ ★ 而它让人以为「启动期与请求期不是一条链」⇒ ★ 于是有人写第二套
# ★ ⇒ ★ 删掉它 ⇒ ★ 那个误解从 API 形态上消失 ★
if grep -qE 'func siblingServiceURL\(r \*http\.Request' "$SITE_DOMAIN"; then
  bad "siblingServiceURL 仍保留未使用的 r 参数 ⇒ 形态上仍误导「两套链」"
else
  ok "siblingServiceURL 无未使用的请求参数"
fi

head_ "⑦ 负控自证：★ 变异（启动侧塞回 os.Getenv）⇒ 本门必须红 ★"
# ★ 复制一份到临时目录、★ 变异、★ 用同一套判据跑一遍 ★
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
cp "$STARTUP" "$TMP/startup.go"
# ★ 变异：★ 在启动侧塞一个 os.Getenv（★ 形态上就是「第二套解析」★）
python3 - "$TMP/startup.go" <<'PYEOF'
import sys
p = sys.argv[1]
s = open(p, encoding='utf-8').read()
s = s.replace('import (\n\t"log/slog"',
              'import (\n\t"log/slog"\n\t"os"', 1)
s = s.replace('\tlanding := admin.SiblingLandingForStartup',
              '\t_ = os.Getenv("FREELLMAPI_PUBLIC_URL")\n\tlanding := admin.SiblingLandingForStartup', 1)
open(p, 'w', encoding='utf-8').write(s)
PYEOF
if grep -qE 'os\.(Getenv|LookupEnv)' "$TMP/startup.go"; then
  ok "负控自证：★ 变异后形态判据命中（★ 门有牙 ★）"
else
  bad "负控自证失败：★ 变异没被命中 ⇒ ① 号判据没牙"
fi

head_ "⑧ 启动期可见性必须**真的被调用**（★ L361 轮实测的缺口 ★）"
# ★★ 为什么这一项必须守（★ 一条实测出来的真空 ★★）：
#
#   ★ L361 轮实测：★ 把 `cmd/gateway/main.go` 里的 `logFreeLLMLanding()` **删掉** ★
#   ★ ⇒ ★ 本门 7/7 仍绿、★ 启动日志钉测 28/28 仍绿 ★
#   ★ ⇒ ★ **没有任何门守「它还在被调用」** ★
#   ★ ⇒ ⇒ 启动期可见性可以**静默消失**而门族全绿 ★
#   ★ ⇒ ⇒ 而这正是本轮修的那个缺陷的**同一类**（★ 「形态缺失」★）
#
# ★ 判据：**main.go 里必须有未被注释的调用**（★ 注释掉的不算 ★）
#
# ★★ 为什么【不】判「调用必须在某个路由注册之前」★★：
#   ★ L361 轮第一版判据加了「调用行号 < 首个 HandleFunc 行号」⇒ ★ **当场翻红** ★
#   ★ ⇒ ★ 查下去才发现：★ main.go 里 6851 行的 HandleFunc 是**早期注册的健康端点**
#   ★   （★ `/api/health/system` ★）、★ 而调用在 8012 ★ ⇒ ★ 「在路由注册之前」那句
#   ★   **注释本身就不准确**（★ 它指的是【admin 路由】注册之前 ★）★
#   ★ ⇒ ★ 而**顺序本来就无关**：★ 落点只读进程 env（★ `os.Getenv`／`LookupEnv` ★）、
#   ★   env 在**进程启动时**就已在 `os.Environ()` 里 ⇒ ★ **不需要等配置加载** ★
#   ★ ⇒ ★ ⇒ ★ 判据只留「调用存在且未被注释」、★ **不臆造一个顺序要求** ★
MAIN_GO="$ROOT/cmd/gateway/main.go"
if [[ ! -f "$MAIN_GO" ]]; then
  bad "缺 $MAIN_GO"
elif ! grep -qE '^[[:space:]]*logFreeLLMLanding\(\)[[:space:]]*$' "$MAIN_GO"; then
  bad "main.go 里没有【未被注释】的 logFreeLLMLanding() 调用 ⇒ 启动期可见性会静默消失"
else
  ok "main.go 里有未被注释的 logFreeLLMLanding() 调用"
fi

head_ "⑨ 负控自证：★ 变异（**删掉 main.go 的接线**）⇒ 本门必须红 ★"
# ★ 复制一份 main.go 到临时目录、★ 注释掉调用、★ 用同一套判据跑一遍 ★
TMP2="$(mktemp -d)"
trap 'rm -rf "$TMP" "$TMP2"' EXIT
cp "$MAIN_GO" "$TMP2/main.go"
python3 - "$TMP2/main.go" <<'PYEOF'
import sys
p = sys.argv[1]
s = open(p, encoding="utf-8").read()
s = s.replace("\tlogFreeLLMLanding()", "\t// logFreeLLMLanding()  // 变异：删掉接线")
open(p, "w", encoding="utf-8").write(s)
PYEOF
if grep -qE '^[[:space:]]*logFreeLLMLanding\(\)[[:space:]]*$' "$TMP2/main.go"; then
  bad "负控自证失败：★ 变异没被命中 ⇒ ⑧ 号判据没牙"
else
  ok "负控自证：★ 变异（删掉接线）后 ⑧ 号判据命中（★ 门有牙 ★）"
fi

echo
echo "════ 汇总 ════"
echo "通过 $PASS / 失败 $FAIL"
[[ "$FAIL" -eq 0 ]] || exit 1

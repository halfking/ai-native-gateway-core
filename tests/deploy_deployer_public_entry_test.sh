#!/usr/bin/env bash
# =============================================================================
# tests/deploy_deployer_public_entry_test.sh — 部署机侧公网入口验收门
# （2026-12-21 llm.itestu.cn 不可访问根因修正轮）
#
# 背景：--via 把部署引擎放到目标机（211）本机执行 ⇒ 引擎里原有的
#   「公网入口 / 版本身份」探针都是**目标机探自己**（--resolve 到 LAN IP）。
#   实测（2026-12-21）：211 的 iptables 链 GWLOAD_L0_20261221 对
#   192.168.31.32→192.168.31.211:443 做 REJECT ⇒ 远端验收全绿，而部署机
#   （客户端真实视角）浏览器连不上 llm.itestu.cn。
#
# 本门锁两件事：
#   A. 静态结构：--via deploy 收尾在远端 ssh 成功之后、置 DD_DEPLOY_COMPLETED=1
#      之前调用 dd_verify_deployer_public_entry；非 deploy 模式在更早处已 exit；
#      探针走系统 DNS（函数体内不得出现 --resolve）；带显式逃生舱。
#   B. 行为（抽取引擎里真函数 + curl/ssh/dig 垫片）：
#      · 可访问且身份一致 ⇒ rc=0，日志报「部署机侧公网入口 OK」
#      · 连接失败（connection refused / 超时）⇒ rc=1，打印失败原因、DNS 解析、
#        目标机 INPUT 拒绝规则摘要与处置建议
#      · 连接失败 + DD_SKIP_DEPLOYER_PUBLIC_CHECK=1 ⇒ rc=0（仅告警）
#      · HTTP 非 200 ⇒ rc=1，原因 http_<code>
#      · /version 不可解析 ⇒ rc=1，原因 version_bad_json
#      · /version 身份与本次构建不同 ⇒ 仅告警 rc=0（公共 DNS 可能指到另一节点）
# =============================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENGINE="$REPO_ROOT/scripts/deploy-seamless-docker.sh"

PASS=0; FAIL=0; FAILED_NAMES=()
ok()  { PASS=$((PASS + 1)); printf '  ✓ %s\n' "$1"; }
bad() { FAIL=$((FAIL + 1)); FAILED_NAMES+=("$1"); printf '  ✗ %s\n' "$1"; }

TMP="$(mktemp -d "${TMPDIR:-/tmp}/deploy-deployer-public.XXXXXX")"
nuke() { [[ -e "${1:-}" ]] && { find "$1" -depth -mindepth 1 -delete 2>/dev/null; rmdir "$1" 2>/dev/null || true; }; return 0; }
trap 'nuke "$TMP"' EXIT

echo "== A. 静态结构 =="
if [[ -f "$ENGINE" ]] && bash -n "$ENGINE" 2>/dev/null; then
  ok "引擎语法通过"
else
  bad "引擎缺失或语法错误"
fi

python3 - "$ENGINE" <<'PY' > "$TMP/static.txt"
import re, sys
s = open(sys.argv[1], encoding="utf-8").read()
res = {}

# 函数存在且函数体内不得出现 --resolve（客户端视角必须走系统 DNS）
m = re.search(r"^dd_verify_deployer_public_entry\(\)\s*\{.*?^\}", s, re.M | re.S)
res["fn"] = bool(m)
body = m.group(0) if m else ""
curl_lines = [ln for ln in body.splitlines() if ln.strip().startswith(("if ! _code=", "elif ! _body=", "\"https://"))]
probe_text = "\n".join(curl_lines)
res["no_resolve"] = bool(m) and ("--resolve" not in probe_text)
res["escape"] = ("DD_SKIP_DEPLOYER_PUBLIC_CHECK" in body) if m else False
res["sys_dns"] = ("https://${DD_DOMAIN}/" in body and "https://${DD_DOMAIN}/version" in body) if m else False

# --via 收尾顺序：远端 ssh 返回码 → 本机验收调用 → DD_DEPLOY_COMPLETED=1 → exit
i_via = s.index("if [[ -n \"$VIA\" ]]; then")
i_rc = s.index("_dd_rc=$?", i_via)
i_call = s.index("if ! dd_verify_deployer_public_entry; then", i_rc)
i_done = s.index("DD_DEPLOY_COMPLETED=1", i_call)
i_exit = s.index("exit $_dd_rc", i_done)
via_tail = s[i_rc:i_exit + len("exit $_dd_rc")]
res["order"] = (i_rc < i_call < i_done < i_exit) and ("exit 1" in s[i_call:i_done]) and ("本次部署按失败返回" in s[i_call:i_done])
# 非 deploy 模式在更早的 `if [[ "$MODE" != "deploy" ]]` 段已 exit，不会被本门误伤
i_non_deploy = s.index('if [[ "$MODE" != "deploy" ]]; then')
res["non_deploy_early_exit"] = i_non_deploy < i_call

# 远端原有公网入口验收保留（不误删）
res["remote_check_kept"] = ("dd_verify_public_entry || dd_fail" in s)

for k, v in res.items():
    print(f"{k}={'OK' if v else 'BAD'}")
print("via_tail_has_check=" + ("OK" if "dd_verify_deployer_public_entry" in via_tail else "BAD"))
PY
for key in fn no_resolve escape sys_dns order non_deploy_early_exit remote_check_kept via_tail_has_check; do
  if grep -qx "${key}=OK" "$TMP/static.txt"; then
    ok "静态：${key}"
  else
    bad "静态：${key}"
  fi
done

echo "== B. 行为（真函数 + 垫片） =="
extract_fn() {
  local fn="$1" start
  start="$(grep -nE "^${fn}\(\)[[:space:]]*\{" "$ENGINE" | head -1 | cut -d: -f1)"
  [[ -n "$start" ]] || return 1
  sed -n "${start},/^}/p" "$ENGINE"
}

mkdir -p "$TMP/bin"
cat > "$TMP/bin/curl" <<'SHIM'
#!/usr/bin/env bash
printf 'curl %s\n' "$*" >> "${STUB_LOG:?}"
url=""
for a in "$@"; do case "$a" in http*) url="$a" ;; esac; done
mode="${STUB_MODE:-ok}"
is_version=0
[[ "$url" == */version ]] && is_version=1
case "$mode" in
  ok)
    if [[ $is_version -eq 1 ]]; then
      printf '{"git_sha":"ca90a61f","build_seq":3518,"runtime_role":"active"}\n'
    else
      printf '200'
    fi ;;
  connect_fail)
    exit 7 ;;
  http_502)
    if [[ $is_version -eq 1 ]]; then exit 22; else printf '502'; fi ;;
  version_bad)
    if [[ $is_version -eq 1 ]]; then printf 'not-json\n'; else printf '200'; fi ;;
  mismatch)
    if [[ $is_version -eq 1 ]]; then
      printf '{"git_sha":"deadbeef","build_seq":9999,"runtime_role":"active"}\n'
    else
      printf '200'
    fi ;;
  *) exit 99 ;;
esac
SHIM
cat > "$TMP/bin/ssh" <<'SHIM'
#!/usr/bin/env bash
printf 'ssh %s\n' "$*" >> "${STUB_LOG:?}"
# 源地址查询（部署机在目标机眼里的地址）
if [[ "$*" == *SSH_CLIENT* ]]; then
  printf '192.168.31.32'
  exit 0
fi
case "${STUB_MODE:-ok}" in
  connect_fail)
    printf '%s\n' "-A INPUT -s 192.168.31.32/32 -p tcp -m tcp --dport 443 -j REJECT --reject-with tcp-reset" ;;
  connect_fail_custom_chain)
    # ★ 真实形态（2026-12-22 审计修正）：REJECT 规则在**自定义链**里，
    #   INPUT 只有一条跳转 ⇒ 只扫 INPUT 的旧实现永远匹配不到 ⇒
    #   成功的切流被误报成失败。
    printf '%s\n' "-A GWLOAD_L0_20261221 -s 192.168.31.32/32 -p tcp -m tcp -m conntrack --ctorigdst 192.168.31.211 --ctorigdstport 443 -j REJECT --reject-with tcp-reset" \
                  "-A INPUT -m comment --comment gwload -j GWLOAD_L0_20261221" ;;
  connect_fail_cidr)
    # CIDR 来源形态：-s 192.168.31.0/24 ⇒ 只按 IP 字面量匹配会漏。
    printf '%s\n' "-A GWLOAD_L0_20261221 -s 192.168.31.0/24 -p tcp -m tcp --dport 443 -j REJECT --reject-with tcp-reset" ;;
  connect_fail_unrelated)
    printf '%s\n' "-A INPUT -i wt0 -j DROP" ;;
esac
exit 0
SHIM
cat > "$TMP/bin/dig" <<'SHIM'
#!/usr/bin/env bash
printf '192.168.31.211\n'
SHIM
chmod +x "$TMP/bin/curl" "$TMP/bin/ssh" "$TMP/bin/dig"

cat > "$TMP/lib.sh" <<'SHIM'
DD_TARGET=211
DD_DOMAIN=llm.itestu.cn
DD_HOST=192.168.31.211
VIA=211
log()  { printf '[%s] %s\n' "$DD_TARGET" "$*" >&2; }
warn() { printf '[%s] WARN: %s\n' "$DD_TARGET" "$*" >&2; }
SHIM
if extract_fn dd_verify_deployer_public_entry >> "$TMP/lib.sh"; then
  ok "从引擎抽取到真函数 dd_verify_deployer_public_entry"
else
  bad "抽取不到 dd_verify_deployer_public_entry"
fi

run_case() {
  local mode="$1"; shift
  local out="$TMP/out.txt"
  : > "$TMP/calls.log"
  (
    export PATH="$TMP/bin:$PATH"
    export STUB_LOG="$TMP/calls.log" STUB_MODE="$mode"
    export DD_TARGET=211 DD_DOMAIN=llm.itestu.cn DD_HOST=192.168.31.211 VIA=211
    export DD_BUILD_SHA=ca90a61f DD_BUILD_SEQ=3518 DD_DEPLOYER_PUBLIC_TRIES=1
    local kv
    for kv in "$@"; do export "$kv"; done
    # shellcheck source=/dev/null
    source "$TMP/lib.sh"
    dd_verify_deployer_public_entry
  ) >"$out" 2>&1
  RC=$?
  OUT="$(cat "$out")"
  CALLS="$(cat "$TMP/calls.log")"
}

# 1) 正常：/ → 200，/version 身份一致
run_case ok
[[ ${RC} -eq 0 && "${OUT}" == *"部署机侧公网入口 OK"* ]] && ok "可访问 + 身份一致 ⇒ rc=0" || bad "可访问场景 rc=${RC} 输出=${OUT}"
if [[ "${CALLS}" == *"https://llm.itestu.cn/"* && "${CALLS}" == *"https://llm.itestu.cn/version"* && "${CALLS}" != *"--resolve"* ]]; then
  ok "探针走系统 DNS 探 / 与 /version（未使用 --resolve）"
else
  bad "探针调用参数不符：${CALLS}"
fi

# 2) 连接失败 + 目标机**无**匹配 443 的拒绝规则 ⇒ fail-closed + 诊断
run_case connect_fail_unrelated
if [[ ${RC} -ne 0 && "${OUT}" == *"connect_failed"* && "${OUT}" == *"部署机 DNS 解析：192.168.31.211"* &&
      "${OUT}" == *"目标机拒绝规则摘要"* && "${OUT}" == *"DD_SKIP_DEPLOYER_PUBLIC_CHECK=1"* ]]; then
  ok "连接失败（无策略性拦截）⇒ rc=${RC}，输出含原因/DNS/目标机规则摘要/处置建议"
else
  bad "连接失败场景不符（rc=${RC}）：${OUT}"
fi

# 2a-bis) ★ 2026-12-22（审计修正）：REJECT 规则在**自定义链**里（INPUT 只有跳转）
#   ⇒ 扫描全部链才能匹配到 ⇒ 判策略性拦截 rc=0（旧实现只扫 INPUT ⇒ 误报失败）。
run_case connect_fail_custom_chain
if [[ ${RC} -eq 0 && "${OUT}" == *"策略性拦截"* && "${OUT}" == *"GWLOAD_L0_20261221"* ]]; then
  ok "策略拦截规则在自定义链里 ⇒ 扫描全部链后判定策略性拦截，rc=0"
else
  bad "自定义链策略拦截场景不符（rc=${RC}）：${OUT}"
fi

# 2a-ter) ★ CIDR 来源形态（-s 192.168.31.0/24）⇒ 前缀归一后也能匹配。
run_case connect_fail_cidr
if [[ ${RC} -eq 0 && "${OUT}" == *"策略性拦截"* ]]; then
  ok "策略拦截规则用 CIDR 来源 ⇒ 前缀归一后判定策略性拦截，rc=0"
else
  bad "CIDR 策略拦截场景不符（rc=${RC}）：${OUT}"
fi

# 2b) 连接失败 + 目标机防火墙**明确**拒绝部署机访问 443 ⇒ 策略性拦截，仅告警 rc=0
run_case connect_fail
if [[ ${RC} -eq 0 && "${OUT}" == *"策略性拦截"* && "${OUT}" == *"dport 443 -j REJECT"* ]]; then
  ok "目标机防火墙策略拦截 443 ⇒ 判定策略性拦截，rc=0（不把成功的切流判成失败）"
else
  bad "策略拦截场景不符（rc=${RC}）：${OUT}"
fi

# 2c) 强制口径：策略拦截也判失败
run_case connect_fail DD_STRICT_DEPLOYER_PUBLIC_CHECK=1
[[ ${RC} -ne 0 && "${OUT}" == *"connect_failed"* ]] && ok "DD_STRICT_DEPLOYER_PUBLIC_CHECK=1 ⇒ 策略拦截也 fail-closed rc=${RC}" || bad "强制口径场景 rc=${RC} 输出=${OUT}"

# 3) 逃生舱：连接失败 + 显式跳过 ⇒ rc=0 仅告警
run_case connect_fail_unrelated DD_SKIP_DEPLOYER_PUBLIC_CHECK=1
[[ ${RC} -eq 0 && "${OUT}" == *"跳过部署机侧公网入口门"* ]] && ok "显式逃生舱 DD_SKIP_DEPLOYER_PUBLIC_CHECK=1 ⇒ 仅告警 rc=0" || bad "逃生舱场景 rc=${RC} 输出=${OUT}"

# 4) HTTP 非 200 ⇒ rc=1 原因 http_502
run_case http_502
[[ ${RC} -ne 0 && "${OUT}" == *"http_502"* ]] && ok "公网返回 502 ⇒ rc=${RC} 原因 http_502" || bad "http_502 场景 rc=${RC} 输出=${OUT}"

# 5) /version 不可解析 ⇒ rc=1 原因 version_bad_json
run_case version_bad
[[ ${RC} -ne 0 && "${OUT}" == *"version_bad_json"* ]] && ok "/version 非 JSON ⇒ rc=${RC} 原因 version_bad_json" || bad "version_bad 场景 rc=${RC} 输出=${OUT}"

# 6) 身份不同 ⇒ 仅告警 rc=0（公共 DNS 可能指到另一节点）
run_case mismatch
if [[ ${RC} -eq 0 && "${OUT}" == *"身份与本轮构建不同"* && "${OUT}" == *"部署机侧公网入口 OK"* ]]; then
  ok "身份与本次构建不同 ⇒ 仅告警 rc=0"
else
  bad "身份不符场景 rc=${RC} 输出=${OUT}"
fi

echo "=========================================="
printf '通过 %d / 失败 %d\n' "$PASS" "$FAIL"
if (( FAIL > 0 )); then
  printf '失败项：\n'; printf '  - %s\n' "${FAILED_NAMES[@]}"
  exit 1
fi

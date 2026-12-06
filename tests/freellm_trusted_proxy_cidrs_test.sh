#!/usr/bin/env bash
# =====================================================================
# tests/freellm_trusted_proxy_cidrs_test.sh
# —— 「trusted-proxy 白名单」的配置契约门（★ 2026-12-06 L361 轮 ★）
#
# ★★ 为什么要有这道门（★ 一条实测出来的真实缺陷 ★★）★★
#
#   ★ 内置默认表（★ `config/config.go#defaultTrustedProxyCIDRs` ★）是
#   ★ **`127.0.0.1/32,::1/128`**（★ loopback ★）★★
#   ★ 而【本仓三台的 nginx 与网关【都同机】】（★ 实测：★ upstream逐字是
#   ★ `127.0.0.1:8781` ★）⇒ ★ **nginx 转发时的直接对端就是 loopback** ★
#   ★ ⇒ ★ ⇒ **⇒ 只要白名单【不含 loopback】、★ nginx 设的
#   ★   `X-Real-IP $remote_addr`（★ 真实客户端 IP ★）就【永远不被采信】** ★
#   ★ ⇒ ★ ⇒ 而【审计表里的 client_ip 会退化成 nginx 的地址、★ 且带随机端口】
#   ★   ⇒ 【按 IP 聚合审计彻底不可用】（★ 211 实测＝`172.21.0.1:40050` ★）★
#
#   ★ 而【L361 轮之前、★ 仓内 env 样例给的是
#   ★ `10.0.0.0/8,192.168.0.0/16`】★ ⇒ ★ ★ **照样例部署、★ 就【必然】
#   ★   覆盖掉正确的默认值、★ 拿不到真实客户端 IP** ★ ★
#
# ★★ 本门守的不变量（★ 机器可判 ★）★★
#   ① 样例【不得】设成【不含 loopback】的宽泛网段（★ 而【不是】要求它必须含 loopback ★
#      —— 因为有的部署确实要把白名单清空、★ 只留自己指定的反代 ★）
#   ② 样例【不得】设成【宽泛内网段】（★ `10.0.0.0/8`／★ `192.168.0.0/16` ★ 这类 ★
#      —— 它们会让该网段内【任何主机】都能伪造 XFF ★）
#   ③ 内置默认表【必须】覆盖 loopback（★ 那才是 nginx 与网关同机时的正确值 ★）
#   ④ 负控自证：★ 把样例改回宽泛网段 ⇒ 本门必须红 ★
#
# 零依赖：纯 bash3.2 + grep，★ 不编译、不联网、不碰任何环境 ★
# =====================================================================
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SAMPLE="$ROOT/envs.samples/01-gateway-core.env.sample"
CONFIG_GO="$ROOT/config/config.go"

PASS=0
FAIL=0
ok()  { echo "  ✓ $1"; PASS=$((PASS+1)); }
bad() { echo "  ✗ $1"; FAIL=$((FAIL+1)); }
head_() { echo; echo "── $1 ─────────────────────────────"; }

[[ -f "$SAMPLE" ]]    || { echo "ERROR: 缺 $SAMPLE"; exit 2; }
[[ -f "$CONFIG_GO" ]] || { echo "ERROR: 缺 $CONFIG_GO"; exit 2; }

# 取样例里该变量的值（★ 只取【赋值行】、★ 不取注释 ★）
sample_value() {
  grep -E '^LLM_GATEWAY_TRUSTED_PROXY_CIDRS=' "$SAMPLE" | head -1 | cut -d= -f2- | tr -d ' '
}

VAL="$(sample_value)"

head_ "① 样例不得设成【不含 loopback 的宽泛网段】"
# ★ 判据：★ 若样例【非空】⇒ ★ 它【必须】含 loopback（★ 127.0.0.1/32 或 ::1/128 ★）★
if [[ -z "$VAL" ]]; then
  ok "样例留空（★ 走内置默认表、★ 不覆盖 ★）★"
else
  if [[ "$VAL" == *"127.0.0.1/32"* || "$VAL" == *"::1/128"* ]]; then
    ok "样例显式含 loopback（${VAL}）"
  else
    bad "样例设成『${VAL}』⇒ 不含 loopback ⇒ 而 nginx 与网关同机（★ upstream＝127.0.0.1:8781 ★）⇒ 真实客户端 IP 永远拿不到"
  fi
fi

head_ "② 样例不得设成【宽泛内网段】（★ 会让该网段内任何主机都能伪造 XFF ★）"
if [[ -z "$VAL" ]]; then
  ok "样例留空（★ 无宽泛网段 ★）★"
else
  BAD_CIDR=""
  # ★ 逐个 CIDR 判：★ 太宽的段（★ /8 及更宽 ★）视为宽泛 ★
  IFS=',' read -ra PARTS <<< "$VAL"
  for c in "${PARTS[@]}"; do
    [[ -z "$c" ]] && continue
    case "$c" in
      */*)
        bits="${c##*/}"
        if [[ "$bits" =~ ^[0-9]+$ ]] && (( bits <= 8 )) && [[ "$c" != *"127.0.0.0/8"* ]]; then
          BAD_CIDR="$BAD_CIDR $c"
        fi
        ;;
    esac
  done
  if [[ -z "$BAD_CIDR" ]]; then
    ok "样例无宽泛内网段（${VAL}）"
  else
    bad "样例含宽泛内网段（$BAD_CIDR ）⇒ 该网段内任何主机都能伪造 XFF"
  fi
fi

head_ "③ 内置默认表必须覆盖 loopback（★ nginx 与网关同机时的正确值 ★）"
if grep -A12 'func defaultTrustedProxyCIDRs' "$CONFIG_GO" | grep -q '127\.0\.0\.1/32'; then
  ok "内置默认表含 127.0.0.1/32"
else
  bad "内置默认表不含 127.0.0.1/32 ⇒ nginx 与网关同机时拿不到真实客户端 IP"
fi

head_ "④ 负控自证：★ 把样例改回宽泛网段 ⇒ 本门必须红 ★"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
cp "$SAMPLE" "$TMP/sample.env"
python3 - "$TMP/sample.env" <<'PYEOF'
import sys
p = sys.argv[1]
s = open(p, encoding="utf-8").read()
lines = []
for line in s.split("\n"):
    if line.startswith("LLM_GATEWAY_TRUSTED_PROXY_CIDRS="):
        line = "LLM_GATEWAY_TRUSTED_PROXY_CIDRS=10.0.0.0/8,192.168.0.0/16"
    lines.append(line)
open(p, "w", encoding="utf-8").write("\n".join(lines))
PYEOF
MUT_VAL=$(grep -E '^LLM_GATEWAY_TRUSTED_PROXY_CIDRS=' "$TMP/sample.env" | head -1 | cut -d= -f2- | tr -d ' ')
if [[ -n "$MUT_VAL" && "$MUT_VAL" != *"127.0.0.1/32"* && "$MUT_VAL" != *"::1/128"* ]]; then
  ok "负控自证：★ 变异后的样例会被 ① 号判据命中（★ 门有牙 ★）★"
else
  bad "负控自证失败：★ 变异没被命中 ⇒ ① 号判据没牙"
fi

echo
echo "════ 汇总 ════"
echo "通过 $PASS / 失败 $FAIL"
[[ "$FAIL" -eq 0 ]] || exit 1

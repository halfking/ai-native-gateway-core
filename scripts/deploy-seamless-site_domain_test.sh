#!/usr/bin/env bash
# =====================================================================
# scripts/deploy-seamless-site_domain_test.sh
#
# ★ 门的作用（2026-12-04 批判式审计轮）：
#
#   154/245 走 scripts/deploy-seamless.sh（systemd 路径、进程直接读 env 文件）。
#   ★ 该路径此前**完全没有**站点域相关的任何处理 ⇒ ⇒ 部署到这两个环境后，
#   ★ 若 env 文件未声明站点域 ⇒ FreeLLM 入口 fail-closed（503）而**无人知晓**。
#
#   ★ 本门守住两条不变量：
#     ① deploy-seamless.sh 必须存在「检查 + 告警」块（把失败可见性提前到部署期）；
#     ② 该块**绝不可**改写运维已有的声明值
#        （★ 站点域是【部署方的事实】、★ 各环境不同 ⇒ 删改＝替运维做决定 ★）。
#
# ★ 负控自证：★ 变异 ②（塞入一个 sed 删除旧行的形态）⇒ 本门当场红。
#
# 用法: bash scripts/deploy-seamless-site_domain_test.sh
# =====================================================================
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENGINE="$SCRIPT_DIR/deploy-seamless.sh"

PASS=0
FAIL=0

ok()   { echo "  ✓ $1"; PASS=$((PASS+1)); }
bad()  { echo "  ✗ $1"; FAIL=$((FAIL+1)); }
head_() { echo; echo "── $1 ─────────────────────────────"; }

[[ -f "$ENGINE" ]] || { echo "ERROR: 缺 $ENGINE"; exit 2; }

head_ "① seamless 路径必须有「站点域已声明」检查"
if grep -qE "grep -qE '\^\(export \)\?\(LLM_GATEWAY_SITE_DOMAIN\|FREELLMAPI_PUBLIC_URL\)=" "$ENGINE"; then
  ok "检查逻辑存在（站点域 / 显式兄弟 URL 任一已声明即视为就绪）"
else
  bad "检查逻辑缺失 ⇒ 154/245 部署时不会提示 FreeLLM 入口将 503"
fi

head_ "② 未声明时必须给出可操作的手工命令"
if grep -q "LLM_GATEWAY_SITE_DOMAIN=<你的域>" "$ENGINE" && grep -q "FREELLMAPI_PUBLIC_URL=https://<兄弟服务基址>" "$ENGINE"; then
  ok "两条手工配置命令都在告警里（站点域 / 显式兄弟 URL）"
else
  bad "告警里缺少可操作的手工命令 ⇒ 运维无法自助"
fi

head_ "③ 声明必须指向 SSOT（★ 运行时副本会被整文件覆盖 ★）"
# ★ 2026-12-04 实测：★ 245 的运行时 env（/opt/.env）在每次部署前会被 SSOT
# ★ （/etc/llm-gateway-go/env）整文件覆盖 ⇒ ★ 写在运行时副本里的声明会被抹掉。
if grep -q "LLM_GATEWAY_SITE_DOMAIN=<你的域>' >> /etc/llm-gateway-go/env" "$ENGINE"; then
  ok "告警里的手工命令指向 SSOT（/etc/llm-gateway-go/env）"
else
  bad "告警未指向 SSOT ⇒ 运维会写进运行时副本 ⇒ 下次部署即被覆盖"
fi
if grep -qE "for _sd_f in \"/etc/llm-gateway-go/env\"" "$ENGINE"; then
  ok "检查覆盖 SSOT 与运行时两个文件"
else
  bad "检查块未覆盖 SSOT 文件"
fi

head_ "④ 绝不覆盖运维已有的声明（负控）"
# ★ 负控：★ 若有人把检查块改成「sed 删旧行再追加」（IR 那段的形态），
# ★ 就会抹掉运维的显式声明 ⇒ ⇒ 这里必须判红。
if grep -qE "sed -i .*LLM_GATEWAY_SITE_DOMAIN=" "$ENGINE" \
   || grep -qE "sed -i .*FREELLMAPI_PUBLIC_URL=" "$ENGINE"; then
  bad "检测到对站点域/兄弟 URL 的 sed 改写 ⇒ 会覆盖运维的声明（不可接受）"
else
  ok "没有任何对 LLM_GATEWAY_SITE_DOMAIN / FREELLMAPI_PUBLIC_URL 的 sed 改写"
fi

head_ "⑤ 不得在 seamless 路径里凭猜测注入域值"
# ★ 「不猜值」的机器可判形式：★ 不得出现把站点域硬写成一个具体域的赋值。
if grep -qE "LLM_GATEWAY_SITE_DOMAIN=(itestu|kxpms)\.cn" "$ENGINE"; then
  bad "seamless 路径里出现了写死的具体域 ⇒ 脚本在替运维做决定"
else
  ok "没有写死的具体域（脚本只检查、不猜值）"
fi

echo
echo "════ 汇总 ════"
echo "通过 $PASS / 失败 $FAIL"
[[ "$FAIL" -eq 0 ]] || exit 1

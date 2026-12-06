#!/usr/bin/env bash
# =====================================================================
# tests/autoupdate_env_wiring_contract_test.sh
# —— 「自更新接线必须进仓内构建/部署链路」契约门
# =====================================================================
#
# ★ 这道门守什么（2026-12-06 自更新审计轮的真缺陷）★
#
#   现象（三端实测，同一个根因的三种形态）：
#     · 211（容器形态）：容器 env 里只有 MAINTAIN_SERVICE_URL，
#       **没有任何 LLM_GATEWAY_UPDATE_*** ⇒ 自动版本检查根本没启用；
#     · 245（systemd）：/etc/llm-gateway-go/env 与 /opt/llm-gateway-go/.env
#       **都没有 LLM_GATEWAY_UPDATE_*** ⇒ 启动日志逐字报
#       「autoupdate: no remote version source configured」；
#     · 154：接线是**运维手工**加的（写在 env 文件里）⇒ 不在仓内 ⇒
#       下一次换机器/重建环境就会丢。
#
#   根因：自更新配置**没有进仓内的构建/部署链路**。
#   ★ 用户口径（本轮硬指令）：编译与配置随环境走（本机按环境构建/部署）
#     ⇒ 「登录 211 手工改 env 文件」既不属于构建流程、也留不下痕迹
#     ⇒ 配置必须是**仓内产物**：部署脚本注入 + unit 模板钉落点 + compose 兜底。
#
#   ★ 还有一层更隐蔽的：**手改会被下次部署抹掉**。
#     · 211：env 文件是**整文件重写**的（deploy-seamless-docker.sh 的
#       GATEWAY-ENV-WRITE 块）⇒ 手改的下次部署即丢；
#     · 245：运行时副本 /opt/llm-gateway-go/.env 每次部署都被 SSOT
#       /etc/llm-gateway-go/env **整文件覆盖** ⇒ 写在运行时副本里的声明
#       **每次部署都会被抹掉**（仓内脚本头注有实录）⇒ 唯一持久位置是 SSOT。
#     ⇒ 所以「写在哪个文件」本身就是判据的一部分，不是细节。
#
# ★ 为什么这道门要有牙（负控）★
#   判据若只看「文件里有没有出现过 LLM_GATEWAY_UPDATE_SOURCE_URL 这几个字」
#   ⇒ 把注入写到**运行时副本**（每次部署被覆盖）或写到**注释里**也能通过
#   ⇒ 那就是「遮蔽型假绿」。
#   ⇒ 故本门**逐条点名落点**（哪段脚本、哪个文件、哪个键、哪条路径），
#     并带三条负控。
#
# ★ 覆盖面
#   · scripts/deploy-seamless-docker.sh  （211 / 容器形态）
#   · scripts/deploy-seamless.sh          （245 / 154 / systemd 形态）
#   · deploy/llmgo-245-canary@.service    （245 蓝绿候选 unit）
#   · deploy/llm-gateway-go-canary@.service（154 蓝绿候选 unit）
#   · docker-compose.yml                  （本地 docker 形态）
#
# 用法：bash tests/autoupdate_env_wiring_contract_test.sh
# 退出码：0=全绿；1=有红（逐条打印判据形态）
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

PASS=0
FAIL=0

ok()  { printf '  ✓ %s\n' "$*"; PASS=$((PASS+1)); }
err() { printf '  ✗ %s\n' "$*"; FAIL=$((FAIL+1)); }

DOCKER_SH="scripts/deploy-seamless-docker.sh"
SEAMLESS_SH="scripts/deploy-seamless.sh"
UNIT_245="deploy/llmgo-245-canary@.service"
UNIT_154="deploy/llm-gateway-go-canary@.service"
COMPOSE="docker-compose.yml"
SSOT="/etc/llm-gateway-go/env"
RUNTIME_245="/opt/llm-gateway-go/.env"

for f in "$DOCKER_SH" "$SEAMLESS_SH" "$UNIT_245" "$UNIT_154" "$COMPOSE"; do
  if [[ ! -f "$f" ]]; then
    err "${f}：文件不存在（判据无法执行）"
  fi
done

# ── 判据 1：211（容器形态）必须把发布源注入**两处** ──────────────────────
#   ① env 文件写入块（跨部署保留：运维在文件里能看见、手改也能被读回）
#   ② GW_ENV 数组（容器实际拿到的环境）
#   ★ 只做 ① 不做 ② ⇒ 容器里读不到；只做 ② 不做 ① ⇒ 下次部署的值无处继承
#     ⇒ 两者都要在。
if [[ -f "$DOCKER_SH" ]]; then
  if grep -q "printf 'export LLM_GATEWAY_UPDATE_SOURCE_URL=%q" "$DOCKER_SH"; then
    ok "211：env 文件写入块注入了 LLM_GATEWAY_UPDATE_SOURCE_URL"
  else
    err "211：env 文件写入块没有注入 LLM_GATEWAY_UPDATE_SOURCE_URL ⇒ 下次部署的继承链断掉"
  fi
  if grep -q '\-e "LLM_GATEWAY_UPDATE_SOURCE_URL=' "$DOCKER_SH"; then
    ok "211：GW_ENV 数组注入了 LLM_GATEWAY_UPDATE_SOURCE_URL（容器实际可读）"
  else
    err "211：GW_ENV 数组没有注入 LLM_GATEWAY_UPDATE_SOURCE_URL ⇒ 容器里读不到发布源"
  fi
  if grep -q '\-e "LLM_GATEWAY_UPDATE_CHECK_INTERVAL=' "$DOCKER_SH"; then
    ok "211：GW_ENV 数组注入了 LLM_GATEWAY_UPDATE_CHECK_INTERVAL"
  else
    err "211：GW_ENV 数组没有注入 LLM_GATEWAY_UPDATE_CHECK_INTERVAL ⇒ 检查间隔落回代码默认 6h"
  fi

  # ── 判据 1bis：211 **不得**注入安装面（假承诺）────────────────────────
  #   211 是容器形态（真机实测：容器内 which systemctl ⇒ NO_SYSTEMCTL、
  #   二进制在镜像内 /app/llm-gateway、运行身份 uid=65532(llmgw) 非 root）
  #   ⇒ 安装器的「换二进制 + systemd 重启」不成立
  #   ⇒ 一旦注入 BIN_PATH/SERVICE_NAME，界面就会给出「点安装即失败」的承诺。
  if grep -q '\-e "LLM_GATEWAY_UPDATE_BIN_PATH=' "$DOCKER_SH" || \
     grep -q '\-e "LLM_GATEWAY_UPDATE_SERVICE_NAME=' "$DOCKER_SH"; then
    err "211：注入了安装面键（BIN_PATH/SERVICE_NAME）⇒ 容器形态没有 systemd 安装面 ⇒ 界面会给出做不到的承诺"
  else
    ok "211：未注入安装面键（容器形态只做检索面，形态诚实）"
  fi
fi

# ── 判据 2：245/154 的接线必须落在 **SSOT**（不是运行时副本）──────────────
#   245 的运行时副本每次部署都被 SSOT 整文件覆盖 ⇒ 写那里等于白写。
if [[ -f "$SEAMLESS_SH" ]]; then
  if grep -q "_ensure_autoupdate_env" "$SEAMLESS_SH"; then
    ok "245/154：部署引擎里有自更新接线函数 _ensure_autoupdate_env"
  else
    err "245/154：部署引擎里没有自更新接线函数 ⇒ 245 的自更新面不会被启用"
  fi
  # 接线函数的落点：必须是 SSOT 路径，且**不得**是 245 的运行时副本。
  if grep -q "local ssot=\"${SSOT}\"" "$SEAMLESS_SH"; then
    ok "245/154：自更新接线的落点是 SSOT（${SSOT}）"
  else
    err "245/154：自更新接线的落点不是 SSOT（${SSOT}）⇒ 每次部署都会被覆盖抹掉"
  fi
  if grep -q "LLM_GATEWAY_UPDATE_ENV_FILE=\$ssot" "$SEAMLESS_SH"; then
    ok "245/154：升级配置合同的主机配置文件指向 SSOT（写进去不会被下次部署抹掉）"
  else
    err "245/154：LLM_GATEWAY_UPDATE_ENV_FILE 没有指向 SSOT ⇒ 升级配置变更会丢"
  fi
  # 反向：不得把声明写进 245 的运行时副本。
  if grep -q ">> *'\?${RUNTIME_245}" "$SEAMLESS_SH"; then
    err "245/154：自更新声明被写进运行时副本（${RUNTIME_245}）⇒ 每次部署都会被 SSOT 整文件覆盖"
  else
    ok "245/154：自更新声明没有写进运行时副本（${RUNTIME_245}）"
  fi
  # 发布源默认值必须指向**真正载有已发布版本**的那台 maintain。
  # ★ 实测（2026-12-06）：154/245 本机的 maintain 里没有任何已发布版本
  #   （/api/v1/updates/latest?current_version=0.0.1 ⇒ 200 且无 version 字段）
  #   ⇒ 只有 211 上的 maintain 载有发版真源 ⇒ 默认值必须是它。
  if grep -q "LLM_GATEWAY_UPDATE_SOURCE_URL:-http://192.168.31.211:8082" "$SEAMLESS_SH"; then
    ok "245/154：发布源默认值指向发版中心（211 上的 maintain，实测有已发布版本）"
  else
    err "245/154：发布源默认值不是 211 上的 maintain ⇒ 指向的 maintain 实测**没有任何已发布版本** ⇒ 永远查不到更新"
  fi
fi

# ── 判据 3：unit 模板必须把安装面钉在**槽位**上（%i 跟随）────────────────
#   ★ 写死端口 ⇒ 蓝绿切换后安装器会去替换**另一个槽位**的二进制
#     （装到「不是自己在跑」的文件上）⇒ 必须是 %i。
UNITS=("$UNIT_245" "$UNIT_154")
UNIT_COUNT=${#UNITS[@]}
for (( i=0; i<UNIT_COUNT; i++ )); do
  u="${UNITS[$i]}"
  [[ -f "$u" ]] || continue
  exec_line="$(grep -m1 '^ExecStart=' "$u" || true)"
  if [[ -z "$exec_line" ]]; then
    err "${u}：找不到 ExecStart 行（判据无法执行）"
    continue
  fi
  if [[ "$exec_line" == *"LLM_GATEWAY_UPDATE_BIN_PATH="*"slots/%i/"* ]]; then
    ok "${u}：LLM_GATEWAY_UPDATE_BIN_PATH 钉在槽位上（slots/%i/…）⇒ 蓝绿切换后仍指向自己在跑的文件"
  else
    err "${u}：LLM_GATEWAY_UPDATE_BIN_PATH 没有钉在 slots/%i 上 ⇒ 蓝绿切换后会装错槽位"
  fi
  if [[ "$exec_line" == *"LLM_GATEWAY_UPDATE_SERVICE_NAME="*"@%i"* ]]; then
    ok "${u}：LLM_GATEWAY_UPDATE_SERVICE_NAME 钉在实例上（…@%i）⇒ 重启的是本实例"
  else
    err "${u}：LLM_GATEWAY_UPDATE_SERVICE_NAME 没有钉在 …@%i 上 ⇒ 重启目标会指向别的槽位"
  fi
done

# ── 判据 3bis：245 槽位里的二进制叫 gateway（不是 llm-gateway-go）────────
#   ★ 写错文件名 ⇒ 安装器去替换一个**不存在的文件** ⇒ 安装永远失败
if [[ -f "$UNIT_245" ]]; then
  exec245="$(grep -m1 '^ExecStart=' "$UNIT_245" || true)"
  if [[ "$exec245" == *"LLM_GATEWAY_UPDATE_BIN_PATH=/opt/llm-gateway-go/slots/%i/gateway"* ]]; then
    ok "245：更新落点的二进制名与 ExecStart 一致（slots/%i/gateway）"
  else
    err "245：更新落点的二进制名与 ExecStart 不一致（ExecStart 跑的是 gateway）⇒ 安装器会替换一个不存在的文件"
  fi
fi

# ── 判据 4：本地 docker 形态也要有接线（覆盖所有环境）────────────────────
if [[ -f "$COMPOSE" ]]; then
  if grep -q "LLM_GATEWAY_UPDATE_SOURCE_URL=" "$COMPOSE"; then
    ok "本地 compose：带 LLM_GATEWAY_UPDATE_SOURCE_URL（本地形态也被覆盖）"
  else
    err "本地 compose：没有 LLM_GATEWAY_UPDATE_SOURCE_URL ⇒ 本地形态不在覆盖范围内"
  fi
fi

# ── 判据 6：本门涉及的脚本里，代码行不得出现「$变量 后紧跟非 ASCII」────────
#   ★ 这不是洁癖，是本轮**当场踩到**的真故障：
#     bash 把 `（$target）` 里的 `target）` 整个当成变量名 ⇒ set -u 下
#     直接报「target…: 未绑定的变量」⇒ **部署在第一步就死**（本轮 245 首跑实测）。
#   ★ 报错信息里那个「带一个乱码字节」就是它 ⇒ 排障时极容易看成编码问题。
#   ⇒ 一律写 `${target}`。
SHELL_SCRIPTS=("$DOCKER_SH" "$SEAMLESS_SH" "scripts/configure-autoupdate.sh")
SH_COUNT=${#SHELL_SCRIPTS[@]}
for (( i=0; i<SH_COUNT; i++ )); do
  s="${SHELL_SCRIPTS[$i]}"
  [[ -f "$s" ]] || continue
  hits="$(perl -ne 'print "$.: $_" if /\$\w+[^\x00-\x7F]/ && !/^\s*#/' "$s" || true)"
  if [[ -z "$hits" ]]; then
    ok "${s}：代码行里没有「\$变量 后紧跟非 ASCII」（bash 会把它当变量名 ⇒ set -u 直接死）"
  else
    err "${s}：存在「\$变量 后紧跟非 ASCII」⇒ bash 报「未绑定的变量」："
    printf '%s\n' "$hits" | sed 's/^/      /'
  fi
done

# ── 判据 7：版本身份约定（三端统一）——末段必须是**发布序号**，不是目标机号 ──
#
# ★ 2026-12-06 自更新审计轮的真缺陷（211 真机读数）：
#     211（docker 形态）的版本串 = "2.6.20-6c5bfa1b-20261206-211"
#     154（systemd 形态）        = "2.6.20-6c5bfa1b-20261206-3238"
#   ⇒ **同一个字段位，两种含义**：docker 路径写的是 target（211/245/154 都是
#     纯数字！），systemd 路径写的是 build_seq。
#   ⇒ 后果：autoupdate/version.go#splitBuildTag 按「末段纯数字 ⇒ 该段是发布
#     序号」判别时，211 的 build_seq 被读成 **211**（真机值其实是 3420）
#     ⇒ 同一个版本身份在两套计数器之间被误读 ⇒ 跨环境版本不可比。
#   ⇒ 目标机号另有 version.json 的 "target" 字段承载（不必挤进版本串）。
if [[ -f "$DOCKER_SH" ]]; then
  if grep -q 'version="%s-%s-%s-%s" % (v.get("git_tag", "dev"), sha, date, new_seq)' "$DOCKER_SH"; then
    ok "211：版本串末段用发布序号 new_seq（与 245/154 的 bump-version.sh 同一约定）"
  else
    err "211：版本串末段不是发布序号 ⇒ docker 与 systemd 两套约定不一致 ⇒ 跨环境版本身份不可比"
  fi
  if grep -q 'version="%s-%s-%s-%s" % (v.get("git_tag", "dev"), sha, date, target)' "$DOCKER_SH"; then
    err "211：版本串末段仍是目标机号（target）⇒ 末段纯数字会被读成 build_seq（211 真机实测：读成 211，实际 3420）"
  else
    ok "211：版本串末段不是目标机号（target 另有字段承载）"
  fi
  if grep -q 'v.update(git_sha=sha, build_date=date, target=target, build_seq=new_seq' "$DOCKER_SH"; then
    ok "211：version.json 仍记录 target 与 build_seq 两个字段（目标机号没有丢）"
  else
    err "211：version.json 的 update 块形态变了 ⇒ target / build_seq 字段可能丢失"
  fi
fi

if [[ -f "scripts/bump-version.sh" ]]; then
  if grep -q 'NEW_VERSION="\${GIT_TAG_PATCH}-\${HEAD_SHA}-\${HEAD_DATE}-\${NEW_SEQ}"' scripts/bump-version.sh; then
    ok "245/154：版本串末段用发布序号 NEW_SEQ（与 211 同一约定）"
  else
    err "245/154：bump-version.sh 的版本串末段不是 NEW_SEQ ⇒ 两套约定不一致"
  fi
fi

# ── 判据 5（负控 ×5）：门必须真的有牙 ────────────────────────────────────
NEG_TMP="$(mktemp -d)"
trap 'rm -rf "$NEG_TMP"' EXIT

# 负控 1：删掉 211 的 GW_ENV 注入 ⇒ 判据 1 的第二条必须翻红。
if [[ -f "$DOCKER_SH" ]]; then
  grep -v '\-e "LLM_GATEWAY_UPDATE_SOURCE_URL=' "$DOCKER_SH" > "$NEG_TMP/docker.sh"
  if grep -q '\-e "LLM_GATEWAY_UPDATE_SOURCE_URL=' "$NEG_TMP/docker.sh"; then
    err "负控失败：删掉 211 的 GW_ENV 注入后，判据 1 仍判绿 ⇒ 门没有牙"
  else
    ok "负控：删掉 211 的 GW_ENV 注入后，判据 1 如期翻红（门有牙）"
  fi
fi

# 负控 2：把 unit 的 %i 换成写死端口 ⇒ 判据 3 必须翻红。
if [[ -f "$UNIT_154" ]]; then
  sed 's#slots/%i/llm-gateway-go#slots/8781/llm-gateway-go#g' "$UNIT_154" > "$NEG_TMP/unit154"
  if grep -m1 '^ExecStart=' "$NEG_TMP/unit154" | grep -q "LLM_GATEWAY_UPDATE_BIN_PATH=.*slots/%i/"; then
    err "负控失败：把 154 的更新落点换成写死端口后，判据 3 仍判绿 ⇒ 门没有牙"
  else
    ok "负控：把 154 的更新落点换成写死端口后，判据 3 如期翻红（门有牙）"
  fi
fi

# 负控 3：把接线落点从 SSOT 换成运行时副本 ⇒ 判据 2 必须翻红。
if [[ -f "$SEAMLESS_SH" ]]; then
  sed "s#local ssot=\"${SSOT}\"#local ssot=\"${RUNTIME_245}\"#" "$SEAMLESS_SH" > "$NEG_TMP/seamless.sh"
  if grep -q "local ssot=\"${SSOT}\"" "$NEG_TMP/seamless.sh"; then
    err "负控失败：把接线落点换成运行时副本后，判据 2 仍判绿 ⇒ 门没有牙"
  else
    ok "负控：把接线落点换成运行时副本后，判据 2 如期翻红（门有牙）"
  fi
fi

# 负控 4：把一个变量后面接上全角括号 ⇒ 判据 6 必须翻红。
if [[ -f "$SEAMLESS_SH" ]]; then
  printf '%s\n' 'x="${1}"' 'echo "值（$x）"' > "$NEG_TMP/cjk.sh"
  neg_hits="$(perl -ne 'print "$.: $_" if /\$\w+[^\x00-\x7F]/ && !/^\s*#/' "$NEG_TMP/cjk.sh" || true)"
  if [[ -z "$neg_hits" ]]; then
    err "负控失败：把 \$x 后面接全角括号后，判据 6 仍判绿 ⇒ 门没有牙"
  else
    ok "负控：把 \$x 后面接全角括号后，判据 6 如期翻红（门有牙）"
  fi
fi

# 负控 5：把 211 的版本串末段改回目标机号 ⇒ 判据 7 必须翻红。
if [[ -f "$DOCKER_SH" ]]; then
  sed 's#date, new_seq))#date, target))#' "$DOCKER_SH" > "$NEG_TMP/docker_ver.sh"
  if grep -q 'date, target))' "$NEG_TMP/docker_ver.sh"; then
    if grep -q 'date, new_seq))' "$NEG_TMP/docker_ver.sh"; then
      err "负控失败：把 211 版本串末段换成目标机号后，判据 7 仍判绿 ⇒ 门没有牙"
    else
      ok "负控：把 211 版本串末段换成目标机号后，判据 7 如期翻红（门有牙）"
    fi
  else
    err "负控失败：变异脚本没生效（sed 形态与仓内不符）⇒ 负控无效"
  fi
fi

echo
echo "── 结果：PASS=${PASS} FAIL=${FAIL}"
if (( FAIL > 0 )); then
  echo "RESULT: FAIL"
  exit 1
fi
echo "RESULT: PASS"
exit 0

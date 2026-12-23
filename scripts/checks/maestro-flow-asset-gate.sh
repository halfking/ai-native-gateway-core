#!/usr/bin/env bash
# =====================================================================
# scripts/checks/maestro-flow-asset-gate.sh
#   —— 「runner 脚本引用的 Maestro flow 必须真实存在」门
#
# ★★ 为什么这道门存在（★ 2026-12-08 12h 审计轮 P2-13 的实测 ★★）：
#   ★ maestro/run-auth-seamless-switch-test.sh 引用了
#     `maestro/flows/27-auth-mode-switch.yaml`，而该文件
#     ★★ **在全谱系历史里从未被添加过**（★ 实测
#        `git log --all --diff-filter=A -- maestro/flows/27-auth-mode-switch.yaml`
#        ⇒ **0 命中** ★）★★
#   ⇒ 脚本用 `if [ -f ... ]` 包着它 ⇒ ★★ **静默跳过** ⇒
#   ⇒ 「认证模式切换的 UI 流程」这条测试**从未真正跑过**，
#      而脚本的汇总把它记成「跳过」⇒ ★ 读起来像「可选」、
#      实际是「资产缺失」★★。
#   ⇒ ★★ 而**没有任何东西会红**：★ 脚本自己判「文件在不在」、
#     ★ 门只判【锚点存在/可命中】⇒ ★★ 这一类缺口**天然静默** ★★
#
# ★★ 本门判的是【引用与资产是否对得上】★★
#   ★ 与既有的 maestro-flow-anchor-gate.sh（判【锚点是否存在】）
#     与 maestro-id-selector-shadow-gate.sh（判【锚点是否可命中】）
#     ★★ 是三件事 ⇒ 三道门必须同时存在 ★★
#
# ★★ 两种引用形态都要抓（★ 实测：★ 只抓一种会漏 ★）：
#   ★ 形态 A：`flows/<名字>.yaml` ⇒ 相对 **maestro/** 解析
#     （★ 例：maestro/run-*.sh 里的写法 ★）
#   ★ 形态 B：`${SCRIPT_DIR}/<名字>.yaml` ⇒ 相对**该脚本自己的目录**解析
#     （★ 例：maestro/flows/*.sh 里的写法 ★★ 这些壳把自己的 YAML 路径
#       存进变量再传给 `maestro test` ⇒ ★ 只扫形态 A 会把它们全漏掉 ★）
#
# ★★ 三态（★ 「跑不了」与「跑红了」必须分得开 ★★）：
#   · 扫描面里一条 flow 引用都读不到 ⇒ **ABORT（EXIT=2）**（★ 门坏了 ★）
#   · 有引用指向的 flow 既不在仓里、**也不在已知缺口登记册**里
#     ⇒ **FAIL（EXIT=1）**
#   · 否则 ⇒ **PASS（EXIT=0）**
#
# ★★ 已知缺口登记册（★ 为什么允许「已知缺口」不判红 ★）：
#   ★ 一道恒红的门等于没有门（★ 仓内既有纪律 ★）⇒ ★ 已知缺口**在册**即可
#   ★ 不判红，但**每次运行都把在册缺口打印出来** ⇒ ★ 缺口始终可见、
#   ★ 而**新的**缺口会立刻判红 ⇒ ★ 这一类静默跳过不会再无声扩散。
#   ★ 反向：★ 登记册里的条目如果**资产已经存在** ⇒ 登记册过期 ⇒ 判红
#     ⇒ ★ 登记册不许空转（★ 与仓内「台账不许空转」同一纪律 ★）。
#
# ★ 运行时依赖：**只有 bash + grep + find + sed** ⇒ 进 CI 快门族。
# =====================================================================
set -euo pipefail

# ★★ 仓内硬约定：★ 任何意外错误 ⇒ 立刻带行号判红 ★★
trap 'printf "FAIL: 脚本在第 %s 行异常退出（★ 这是门自身的缺陷、★ 不是判据红）\n" "$LINENO" >&2; exit 1' ERR

# ★ MAESTRO_FLOW_ASSET_ROOT 只给夹具测试用（★ 让判据逻辑能在没有真仓的
#   机器上被验证 ★）⇒ 默认取本脚本所在仓根。
REPO_ROOT="${MAESTRO_FLOW_ASSET_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}"
cd "$REPO_ROOT" || exit 1

FAIL=0
note() { printf '%s\n' "$*"; }
bad()  { printf 'FAIL: %s\n' "$*" >&2; FAIL=$((FAIL+1)); }
abort() { printf 'ABORT: %s\n' "$*" >&2; exit 2; }

# ── 已知缺口登记册 ─────────────────────────────────────────────────────
#
# ★ 键＝**仓根相对路径**（★ 一行一个 ★）★ 值＝一句理由（★ 理由不许空 ★）。
known_gap_reason() {
  case "$1" in
    # ★ ★★ 2026-12-23 L468 12h 审计轮（D-29）：★ **删掉已过期的缺口登记** ★★
    #   ⇒ ★ 该资产（★ `maestro/flows/27-auth-mode-switch.yaml` ★）**现已存在**
    #     （★ 实测：★ `67815ff88c`（2026-12-08）把它加进来了、★ 文件在仓内 ★★）
    #   ⇒ ★ 而登记册还在写「★ 全谱系历史里从未被添加过 ★」⇒ ⇒ **登记册过期**
    #     ⇒ ⇒ 门按「★ 登记册不许空转 ★」判红 ⇒ ⇒ **删行**（★ 资产已在、★ 缺口不存在了 ★★）
    "maestro/flows/24-casdoor-oauth.yaml")
      printf '%s' "Casdoor OAuth 集成 flow：★ 包裹它的壳 maestro/flows/24-casdoor-oauth.sh 在仓内、★ 但它包的 YAML 从未添加（★ 实测 git log --all --diff-filter=A ⇒ 0 命中 ★）⇒ ★ 该壳**无任何调用方**（★ 实测全仓检索 ⇒ 0 命中 ★）⇒ ★ 孤儿资产 ⇒ 登记为待补资产。"
      ;;
    "maestro/flows/25-manual-org-assignment.yaml")
      printf '%s' "手动 org_id 分配 flow：★ 同 24（★ 壳 maestro/flows/25-manual-org-assignment.sh 在仓内、★ 它包的 YAML 从未添加、★ 且无任何调用方 ★）⇒ 登记为待补资产。"
      ;;
    "maestro/flows/26-org-isolation.yaml")
      printf '%s' "组织级权限隔离 flow：★ 同 24（★ 壳 maestro/flows/26-org-isolation.sh 在仓内、★ 它包的 YAML 从未添加、★ 且无任何调用方 ★）⇒ 登记为待补资产。"
      ;;
    *)
      return 1
      ;;
  esac
}

# ── 扫描面 ─────────────────────────────────────────────────────────────
#
# ★ 扫 maestro/ 下的**全部** shell 脚本（★ runner 与 flows/ 下的壳 ★）
#   ⇒ ★ **不扫** scripts/checks/（★ 那两道门自己写 _probe.yaml 夹具 ★）
#     ⇒ ★ 否则会把「门自己造的夹具」误判成缺口。
scripts=()
while IFS= read -r line; do
  [ -n "$line" ] && scripts+=("$line")
done < <(find maestro -type f -name '*.sh' 2>/dev/null | sort)

if [ "${#scripts[@]}" -eq 0 ]; then
  abort "maestro/ 下一个 .sh 都没有 ⇒ 扫描面不对（★ 这是门坏了、★ 不是判据绿 ★）"
fi
note "扫描面：maestro/ 下 ${#scripts[@]} 个 shell 脚本"

# ── 判据 ───────────────────────────────────────────────────────────────
total_refs=0
missing_new=0
missing_known=0
stale_registry=0

for script in "${scripts[@]}"; do
  script_dir="$(dirname "$script")"
  resolved=()

  # 形态 A：`flows/<名字>.yaml` ⇒ 相对 maestro/ 解析。
  while IFS= read -r name; do
    [ -n "$name" ] && resolved+=("maestro/${name}")
  done < <(grep -o 'flows/[A-Za-z0-9_.-]*\.yaml' "$script" 2>/dev/null | sort -u || true)

  # 形态 B：`${SCRIPT_DIR}/<名字>.yaml` ⇒ 相对该脚本自己的目录解析。
  # ★ 用「取 basename」而不是「剥前缀」（★ BSD sed（★ macOS 自带 ★）的
  #   `\?` 不是通用扩展 ⇒ ★ 前缀剥法在 macOS 上会静默不生效 ★）。
  while IFS= read -r name; do
    [ -n "$name" ] && resolved+=("${script_dir}/${name}")
  done < <(grep -oE '(\$\{SCRIPT_DIR\}|\$SCRIPT_DIR)/[A-Za-z0-9_.-]+\.yaml' "$script" 2>/dev/null \
            | sed 's#^.*/##' | sort -u || true)

  for path in "${resolved[@]}"; do
    total_refs=$((total_refs+1))
    if [ -f "$path" ]; then
      # ★ 在册缺口但资产**已存在** ⇒ 登记册过期 ⇒ 判红（★ 台账不许空转 ★）。
      if known_gap_reason "$path" >/dev/null 2>&1; then
        bad "登记册已过期：${path} 现在**存在**⇒ 请把它从登记册里删掉"
        stale_registry=$((stale_registry+1))
      fi
      continue
    fi
    if known_gap_reason "$path" >/dev/null 2>&1; then
      missing_known=$((missing_known+1))
      note "  ⊘ 在册缺口（不判红）：${path}"
      note "      理由：$(known_gap_reason "$path")"
      continue
    fi
    bad "${script} 引用的 ${path} **不存在** ⇒ 该 UI 测试会**静默跳过**" \
        "⇒ 请补齐 flow 资产，或把它登记进本门的已知缺口登记册（★ 登记时必须写清理由 ★）"
    missing_new=$((missing_new+1))
  done
done

if [ "${total_refs}" -eq 0 ]; then
  abort "扫到 0 条 flow 引用 ⇒ 提取器坏了（★ **不是**判据绿 ★）"
fi

note "flow 引用：${total_refs} 条｜在册缺口 ${missing_known} 条｜新缺口 ${missing_new} 条｜过期登记 ${stale_registry} 条"

if [ "${missing_new}" -ne 0 ] || [ "${stale_registry}" -ne 0 ]; then
  printf '\n' >&2
  printf '   引用与资产对不上 ⇒ 有一类 UI 测试**在静默跳过**（★ 脚本自己判文件在不在 ⇒ 没人红 ★）。\n' >&2
  printf '   修法：① 补齐 flow 资产；★ 或 ② 登记进本门的已知缺口登记册（★ 理由不许空 ★）。\n' >&2
  exit 1
fi

note "✅ 脚本引用的 flow 全部对得上（在册缺口 ${missing_known} 条已打印）"
exit 0

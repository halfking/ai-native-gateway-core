#!/usr/bin/env bash
# =====================================================================
# tests/deploy_seq_global_test.sh — 全局统一 build_seq 取号门（L434 轮）
#
# ★ 锁定的语义（★ owner 决策 2026-12-16 ★）
#   1. **同一构建 ⇒ 同一个号**：仓内 version.json 的 git_sha == 本次 HEAD
#      ⇒ 复用它的 build_seq（★ 不 +1，且**不联网** ★）。
#   2. **新构建 ⇒ 全局统一 +1**：max(仓内 seq, 部署机 floor, 三端在役最高号) + 1。
#   3. **探测不到任一端 ⇒ 拒绝取新号**（fail-closed），且**不写任何版本文件**。
#   4. **源码树脏（版本文件除外）⇒ 不复用**，按新构建取号。
#   5. **--seq N 仍只在 N 更大时覆盖**（运维声明的强制号）。
#   6. **211 的 docker 路径**：号由部署机下发（DD_BUILD_SEQ），目标机不自增；
#      拿不到号 ⇒ 拒绝部署。
#
# ★ 本门带**变异自证**（三条负控）：把实现改坏 ⇒ 对应断言必须转红。
#   ★ 「没炸」不等于「判据有效」——R152 轮那道恒绿门的教训。
#
# offline-only：全部在 mktemp 沙箱里跑；三端探测用**不可达地址**模拟。
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PASS=0; FAIL=0; EXPECTED_RED=0
EXPECT_RED=0   # 变异组里置 1：此时的红是**预期**的，不计入失败
ok()  { printf 'PASS %s\n' "$1"; ((PASS++)); }
bad() {
  if [[ "$EXPECT_RED" == "1" ]]; then
    printf 'EXPECTED-RED %s\n' "$1"; ((EXPECTED_RED++))
  else
    printf 'FAIL %s\n' "$1" >&2; ((FAIL++))
  fi
}

SANDBOX="$(mktemp -d /tmp/deploy-seq-global.XXXXXX)"
trap 'rm -rf "$SANDBOX"' EXIT
OUT="$SANDBOX/out.txt"

# ── 夹具：最小假 checkout（带 bump-version.sh + deploy-seq-align.sh）──
#   $1=目录 $2=脚本来源目录 $3=version.json 的 build_seq $4=version.json 的 git_sha
make_fake_repo() {
  local dir="$1" src="$2" seq="$3" sha="$4"
  mkdir -p "$dir/scripts" "$dir/web/public" "$dir/web/dist"
  cp "$src/bump-version.sh" "$dir/scripts/"
  cp "$src/deploy-seq-align.sh" "$dir/scripts/"
  printf 'fake-%s\n' "$seq" > "$dir/VERSION"
  cat > "$dir/version.json" <<EOF
{"version": "9.9.9-fake-$seq", "git_tag": "9.9.9", "git_sha": "$sha", "build_seq": $seq, "build_date": "20260101", "module": "llm-gateway-go"}
EOF
  cp "$dir/version.json" "$dir/web/public/version.json"
  printf 'source placeholder\n' > "$dir/src.txt"
  git init -q "$dir"
  git -C "$dir" config user.email t@example.invalid
  git -C "$dir" config user.name t
  git -C "$dir" add -A
  git -C "$dir" commit -qm 'fixture'
  git -C "$dir" tag 9.9.9
}

head_sha8() { git -C "$1" rev-parse --short=8 HEAD; }

set_version() { # $1=repo $2=seq $3=sha
  local dir="$1" seq="$2" sha="$3"
  cat > "$dir/version.json" <<EOF
{"version": "9.9.9-fake-$seq", "git_tag": "9.9.9", "git_sha": "$sha", "build_seq": $seq, "build_date": "20260101", "module": "llm-gateway-go"}
EOF
  cp "$dir/version.json" "$dir/web/public/version.json"
}

run_bump() { # $1=repo，其余=bump 参数；结果写 $OUT，退出码写 $RC
  local repo="$1"; shift
  ( cd "$repo" && bash scripts/bump-version.sh "$@" ) >"$OUT" 2>&1
  RC=$?
}
target_seq() { sed -n 's/.*target:  seq=\([0-9]*\).*/\1/p' "$OUT" | head -1; }

# 三端不可达（fail-closed 场景用）
export SEQ_ALIGN_SSH_245="root@127.0.0.1"
export SEQ_ALIGN_SSH_245_PORT="1"
export SEQ_ALIGN_SSH_154="root@127.0.0.1"
export SEQ_ALIGN_SSH_154_PORT="1"
export SEQ_ALIGN_SSH_211="root@127.0.0.1"
export SEQ_ALIGN_PROBE_TIMEOUT="3"

# ── 断言组：针对某个脚本目录跑 6 条语义 ───────────────────────────
#   用法：check_all <脚本目录> <标签> <期望: pass|fail>
#   ★ 期望=fail 时用于**变异负控**（实现被改坏 ⇒ 这组必须报红）。
check_all() {
  local src="$1" tag="$2" expect="$3"
  local base="$SANDBOX/$tag"
  mkdir -p "$base"
  local rc_group=0

  # ① 同一构建 ⇒ 复用，且不联网（★ 不给 fleet 声明、探测全不可达 ★）
  local r1="$base/r1"; make_fake_repo "$r1" "$src" 3455 "deadbeef"
  local h1; h1="$(head_sha8 "$r1")"
  set_version "$r1" 3455 "$h1"
  LLM_GATEWAY_BUILD_SEQ_FLEET_MAX= LLM_GATEWAY_BUILD_SEQ_FLOOR_DIR="$base/floor1" \
    run_bump "$r1" --dry-run
  local t1; t1="$(target_seq)"
  if [[ "$RC" -eq 0 && "$t1" == "3455" ]]; then
    ok "[$tag] ① 同一构建复用同号（3455）且不联网"
  else
    bad "[$tag] ① 同一构建应复用 3455（不 +1、不探测），得到 rc=$RC seq='$t1'"
    rc_group=1
  fi

  # ② 新构建 ⇒ 全局 +1（fleet 最高号 5000 ⇒ 5001）
  local r2="$base/r2"; make_fake_repo "$r2" "$src" 3455 "deadbeef"
  LLM_GATEWAY_BUILD_SEQ_FLEET_MAX=5000 LLM_GATEWAY_BUILD_SEQ_FLOOR_DIR="$base/floor2" \
    run_bump "$r2" --dry-run
  local t2; t2="$(target_seq)"
  if [[ "$RC" -eq 0 && "$t2" == "5001" ]]; then
    ok "[$tag] ② 新构建取 fleet 最高号 +1（5000 ⇒ 5001）"
  else
    bad "[$tag] ② 新构建应为 5001，得到 rc=$RC seq='$t2'"
    rc_group=1
  fi

  # ③ 探测不完整 ⇒ 拒绝取新号，且**不写版本文件**
  local r3="$base/r3"; make_fake_repo "$r3" "$src" 3455 "deadbeef"
  local before; before="$(cat "$r3/version.json")"
  LLM_GATEWAY_BUILD_SEQ_FLEET_MAX= LLM_GATEWAY_BUILD_SEQ_FLOOR_DIR="$base/floor3" \
    run_bump "$r3"
  local after; after="$(cat "$r3/version.json")"
  if [[ "$RC" -ne 0 && "$before" == "$after" ]]; then
    ok "[$tag] ③ 探测不完整 ⇒ 拒绝取新号且未写版本文件"
  else
    bad "[$tag] ③ 探测不完整应拒绝（rc≠0）且不改版本文件，得到 rc=$RC 文件变化=$([[ "$before" == "$after" ]] && echo 否 || echo 是)"
    rc_group=1
  fi

  # ④ 源码树脏 ⇒ 不复用
  local r4="$base/r4"; make_fake_repo "$r4" "$src" 3455 "deadbeef"
  local h4; h4="$(head_sha8 "$r4")"
  set_version "$r4" 3455 "$h4"
  printf 'dirty\n' >> "$r4/src.txt"
  LLM_GATEWAY_BUILD_SEQ_FLEET_MAX=5000 LLM_GATEWAY_BUILD_SEQ_FLOOR_DIR="$base/floor4" \
    run_bump "$r4" --dry-run
  local t4; t4="$(target_seq)"
  if [[ "$RC" -eq 0 && "$t4" == "5001" ]]; then
    ok "[$tag] ④ 源码树脏 ⇒ 不复用，按新构建取号（5001）"
  else
    bad "[$tag] ④ 脏树应取新号 5001，得到 rc=$RC seq='$t4'"
    rc_group=1
  fi

  # ⑤ --seq 更大时覆盖（复用路径上的强制号 = 重发同一构建的出口）
  local r5="$base/r5"; make_fake_repo "$r5" "$src" 3455 "deadbeef"
  local h5; h5="$(head_sha8 "$r5")"
  set_version "$r5" 3455 "$h5"
  LLM_GATEWAY_BUILD_SEQ_FLEET_MAX= LLM_GATEWAY_BUILD_SEQ_FLOOR_DIR="$base/floor5" \
    run_bump "$r5" --dry-run --seq 3460
  local t5; t5="$(target_seq)"
  if [[ "$RC" -eq 0 && "$t5" == "3460" ]]; then
    ok "[$tag] ⑤ --seq 3460 覆盖复用号 3455"
  else
    bad "[$tag] ⑤ --seq 3460 应覆盖，得到 rc=$RC seq='$t5'"
    rc_group=1
  fi

  # ⑥ fleet 声明更高时，即使复用路径也取更高者
  local r6="$base/r6"; make_fake_repo "$r6" "$src" 3455 "deadbeef"
  LLM_GATEWAY_BUILD_SEQ_FLEET_MAX=9000 LLM_GATEWAY_BUILD_SEQ_FLOOR_DIR="$base/floor6" \
    run_bump "$r6" --dry-run
  local t6; t6="$(target_seq)"
  if [[ "$RC" -eq 0 && "$t6" == "9001" ]]; then
    ok "[$tag] ⑥ fleet 最高号 9000 ⇒ 新构建 9001"
  else
    bad "[$tag] ⑥ 应为 9001，得到 rc=$RC seq='$t6'"
    rc_group=1
  fi

  GROUP_RC=$rc_group
}

# ── 211 docker 路径的静态判据（指名形态，不只看退出码）──────────────
check_docker() {
  local engine="$1" tag="$2"
  local hits=0
  if grep -q "DD_BUILD_SEQ='\${DD_BUILD_SEQ}'" "$engine"; then
    ok "[$tag] docker：--via 把 DD_BUILD_SEQ 下发给目标机"
  else
    bad "[$tag] docker：--via 的 ssh 命令行没有下发 DD_BUILD_SEQ"; hits=1
  fi
  if grep -q 'DD_BUILD_SEQ 未下发或非法' "$engine"; then
    ok "[$tag] docker：目标机侧有 fail-closed 门（拿不到号即拒绝）"
  else
    bad "[$tag] docker：缺少 DD_BUILD_SEQ 的 fail-closed 门"; hits=1
  fi
  if grep -q 'path, sha, target, other, floor_file, override = sys.argv\[1:7\]' "$engine" \
     && grep -q 'new_seq = forced if forced > 0 else base + 1' "$engine"; then
    ok "[$tag] docker：取号块以部署机下发的号为准（不再自增）"
  else
    bad "[$tag] docker：取号块没有消费下发号（仍在目标机自增）"; hits=1
  fi
  DOCKER_RC=$hits
}

# ══ 正式断言：真实实现必须全绿 ═════════════════════════════════════
check_all "$REPO_ROOT/scripts" "real" "pass"
REAL_RC=$GROUP_RC
check_docker "$REPO_ROOT/scripts/deploy-seamless-docker.sh" "real"
REAL_DOCKER_RC=$DOCKER_RC

# ══ 变异负控：把实现改坏 ⇒ 对应断言必须转红 ════════════════════════
#   M1：去掉「同一构建复用」快速路径
M1="$SANDBOX/m1"; mkdir -p "$M1"
cp "$REPO_ROOT/scripts/bump-version.sh" "$M1/"
sed 's|if \[\[ -n "\$build_sha" \&\& "\$dirty" == 0 \&\& "\$local_sha" == "\$build_sha" \]\] \&\& (( local_seq > 0 )); then|if false; then|' \
  "$REPO_ROOT/scripts/deploy-seq-align.sh" > "$M1/deploy-seq-align.sh"
if ! grep -q 'if false; then' "$M1/deploy-seq-align.sh"; then
  bad "[m1] 变异未注入（sed 没匹配上）⇒ 负控无效"
else
  _red_before=$EXPECTED_RED
  EXPECT_RED=1
  check_all "$M1" "m1-去掉复用" "fail"
  EXPECT_RED=0
  if (( EXPECTED_RED > _red_before )); then
    ok "[m1] 负控生效：去掉复用路径 ⇒ 断言转红（$((EXPECTED_RED - _red_before)) 条）"
  else
    bad "[m1] ★ 负控失效：去掉复用路径后断言仍全绿 ⇒ 这道门没有牙"
  fi
fi

#   M2：把 fail-closed 改成放行
M2="$SANDBOX/m2"; mkdir -p "$M2"
cp "$REPO_ROOT/scripts/bump-version.sh" "$M2/"
sed 's|^    exit 3$|    return 0|' "$REPO_ROOT/scripts/deploy-seq-align.sh" > "$M2/deploy-seq-align.sh"
if ! grep -q '^    return 0$' "$M2/deploy-seq-align.sh"; then
  bad "[m2] 变异未注入（sed 没匹配上）⇒ 负控无效"
else
  _red_before=$EXPECTED_RED
  EXPECT_RED=1
  check_all "$M2" "m2-放行探测失败" "fail"
  EXPECT_RED=0
  if (( EXPECTED_RED > _red_before )); then
    ok "[m2] 负控生效：探测失败放行 ⇒ 断言转红（$((EXPECTED_RED - _red_before)) 条）"
  else
    bad "[m2] ★ 负控失效：探测失败放行后断言仍全绿 ⇒ 这道门没有牙"
  fi
fi

#   M3：docker 引擎不再下发 DD_BUILD_SEQ
M3="$SANDBOX/m3-engine.sh"
sed "s|DD_BUILD_SEQ='\${DD_BUILD_SEQ}'||" "$REPO_ROOT/scripts/deploy-seamless-docker.sh" > "$M3"
if grep -q "DD_BUILD_SEQ='\${DD_BUILD_SEQ}'" "$M3"; then
  bad "[m3] 变异未注入（sed 没匹配上）⇒ 负控无效"
else
  _red_before=$EXPECTED_RED
  EXPECT_RED=1
  check_docker "$M3" "m3-不下发"
  EXPECT_RED=0
  if (( EXPECTED_RED > _red_before )); then
    ok "[m3] 负控生效：不下发 DD_BUILD_SEQ ⇒ 静态判据转红（$((EXPECTED_RED - _red_before)) 条）"
  else
    bad "[m3] ★ 负控失效：不下发后静态判据仍全绿 ⇒ 这道门没有牙"
  fi
fi

printf '\n summary: %d passed, %d failed（预期红 %d 条来自变异负控，不计入失败）\n' "$PASS" "$FAIL" "$EXPECTED_RED"
(( FAIL == 0 ))

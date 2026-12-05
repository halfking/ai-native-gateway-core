#!/bin/bash
# =====================================================================
# mock-only 迁移失败台账的**读取口径**（★ L353 轮新增 ★）
# =====================================================================
# ★ 为什么要有这个文件：★ 上一轮（★ L347／L349 轮登记的「模拟供应商腿两处量具不一致」★）
# ★ 只修了「压测脚本读错路径」那一处 ⇒ ★ 而**起栈脚本那一侧**还有**第三处** ★
# ★ ⇒ ★ 本文件把「台账到底读到没有、读到的算哪一代」这件事**收成一个函数** ★
# ★ ⇒ ★ 起栈脚本与压测脚本**共用同一口径** ⇒ ★ 两份读数不再打架 ★
#
# ★ ★★ 【★ 为什么原口径会「假绿」★★】★★：
# ★ 起栈脚本原写法＝`docker exec pg cat /tmp/mock-only-migration-failures.txt || true`
# ★ ⇒ ★ **读不到时 `|| true` 把失败吞掉** ⇒ ★ 变量为空 ⇒ ★ 条数算成 0 ⇒ ★
# ★ 于是打印**绿色**的 `ok "migration ledger: 0 failures"` ★
# ★ ⇒ ★ 而那 22 个迁移**其实失败了** ⇒ ★ ⇒ ★ **假绿** ★
# ★ ⇒ ★ 触发路径＝**`down`（★ 保留卷 ★）后再 `up`** ⇒ ★ PG 容器被重建 ⇒ ★
# ★ 容器可写层里的 `/tmp/...` 随之消失 ⇒ ★ 而 init **只在全新卷上跑一次** ⇒ ★
# ★ ⇒ ★ 那条绿线**必现** ⇒ ★ 而压测脚本读的是**宿主落盘副本** ⇒ ★
# ★ ⇒ ★ **闸门说 0、报告说 22** ★ ⇒ ★ 两份读数打架 ★
#
# ★ ★★ 【★ 三态口径（★ 本文件的核心 ★）★★】★★：
# ★ ① **pg-init**   ＝ 容器副本在（★ 本轮 init 采集到、★ 哪怕是 0 条 ★）★ ⇒ ★ 权威读数 ★
# ★ ② **host-copy** ＝ 容器副本不在、但**宿主落盘副本**在（★ PG 容器已重建、★ 本轮 init 未重跑 ★）
# ★    ⇒ ★ 用落盘副本的条数、★ 但**必须标出来源**（★ 不是本轮采集 ★）★
# ★ ③ **not-collected** ＝ 两者都不在 ⇒ ★ **「未采集」** ⇒ ★
# ★    ⇒ ★ ★ 绝不写成「0 条」★ ⇒ ★ 绝不打绿 ★
#
# ★ 【★ 单一真源 ★】：★ 落盘副本 `reports/migration-failures.txt`（★ 逐字副本 ★）
# ★ ＋ 伴生 meta `reports/migration-failures.meta`（★ 记来源／采集时刻／卷标识 ★）
# ★ ⇒ ★ meta 让报告能说清「这 22 条是哪一代的」★ ⇒ ★ 不用猜 ★
# =====================================================================

# ★ 解析台账正文里「失败条目」的条数（★ 条目标题行以 `=== ` 开头 ★）。
migration_ledger_count() {
  local file="$1"
  [[ -f "$file" ]] || { echo ""; return 0; }
  grep -c '^=== ' "$file" 2>/dev/null || echo ""
}

# ★ 写 meta（★ 一行 JSON、★ 无依赖 ★）。
migration_ledger_write_meta() {
  local meta_path="$1" present="$2" count="$3" source="$4" collected_at="$5" volume_id="$6"
  local dir
  dir=$(dirname "$meta_path")
  mkdir -p "$dir" 2>/dev/null || true
  # ★ present 写成 JSON 的 true/false（★ 不是 1/0 ★）★ ⇒ ★ 读者不用猜 ★
  local jpresent="false"
  [[ "$present" = "1" ]] && jpresent="true"
  cat > "$meta_path" <<EOF
{"present": ${jpresent}, "count": ${count}, "source": "${source}", "collected_at": "${collected_at}", "volume_id": "${volume_id}"}
EOF
}

# ★ 唯一的判定入口。
#
# ★ 入参：★
# ★   $1 ＝ 容器副本的**本地物化路径**（★ 调用方用 `docker exec … cat` 落到这儿 ★；★ 文件不存在＝容器里没有 ★）
# ★   $2 ＝ 宿主落盘副本路径（★ reports/migration-failures.txt ★）
# ★   $3 ＝ meta 路径（★ reports/migration-failures.meta ★）
# ★   $4 ＝ 当前卷标识（★ 用来分辨「跨代副本」★）
#
# ★ 出参（★ 全局变量 ★）：★ LEDGER_PRESENT（★ 1/0 ★）／LEDGER_COUNT（★ 空串＝没数出来 ★）／LEDGER_SOURCE ★
resolve_migration_ledger() {
  local container_copy="$1" host_copy="$2" meta_path="$3" volume_id="$4"
  local now count

  now=$(date -u +%Y-%m-%dT%H:%M:%SZ)

  if [[ -f "$container_copy" ]]; then
    # ★ ① 本轮 init 采集到（★ 哪怕 0 条 ★）⇒ ★ 权威 ★
    count=$(migration_ledger_count "$container_copy")
    [[ -z "$count" ]] && count=0
    LEDGER_PRESENT=1
    LEDGER_COUNT="$count"
    LEDGER_SOURCE="pg-init"
    mkdir -p "$(dirname "$host_copy")" 2>/dev/null || true
    cp "$container_copy" "$host_copy" 2>/dev/null || true
  elif [[ -f "$host_copy" ]]; then
    # ★ ② 容器副本没了（★ 容器被重建 ★）⇒ ★ 落盘副本在 ⇒ ★ **用它、★ 但标来源** ★
    count=$(migration_ledger_count "$host_copy")
    [[ -z "$count" ]] && count=0
    LEDGER_PRESENT=1
    LEDGER_COUNT="$count"
    LEDGER_SOURCE="host-copy"
  else
    # ★ ③ 两边都没有 ⇒ ★ **未采集**（★ 不是 0 条 ★）★
    LEDGER_PRESENT=0
    LEDGER_COUNT=""
    LEDGER_SOURCE="not-collected"
  fi

  local meta_count="null"
  [[ "$LEDGER_PRESENT" = "1" ]] && meta_count="$LEDGER_COUNT"
  migration_ledger_write_meta "$meta_path" "$LEDGER_PRESENT" "$meta_count" \
    "$LEDGER_SOURCE" "$now" "$volume_id"
}

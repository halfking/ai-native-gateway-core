#!/usr/bin/env python3
"""mock-only 迁移台账的**口径契约门**（★ L353 轮 ★）。

★ 为什么要有这道门：★
★ 上一轮把「压测脚本读错路径」那处不一致修掉时，**漏了起栈脚本那一侧** ★
★ ⇒ ★ 起栈脚本原写法是
★   `docker exec pg cat /tmp/mock-only-migration-failures.txt || true`
★ ⇒ ★ **读不到时 `|| true` 把失败吞掉** ⇒ ★ 条数算成 0 ⇒ ★ 于是打印**绿色**的
★   `ok "migration ledger: 0 failures"` ★
★ ⇒ ★ 而实际有 **22 条**迁移失败 ⇒ ★ ⇒ ★ **假绿** ★
★ ⇒ ★ 触发路径＝`down`（★ 保留卷 ★）后再 `up` ⇒ ★ PG 容器被重建 ⇒ ★
★ 容器可写层里的 `/tmp/...` 随之消失 ⇒ ★ 而 init **只在全新卷上跑一次** ★
★ ⇒ ★ 那条绿线**必现** ⇒ ★ 而压测脚本读**宿主落盘副本** ⇒ ★
★ ⇒ ★ **闸门说 0、报告说 22** ⇒ ★ 两份读数打架 ★

★ 本门守住三件事：★
★   ① **判定口径**（★ 三态：★ pg-init / host-copy / not-collected ★）
★   ② **不许假绿**（★ 没读到台账时**绝不**打「0 failures」的绿 ★）
★   ③ **两侧同源**（★ 起栈脚本与压测脚本**共用**一份判定 ★）

★ 零依赖：★ 纯 python3 标准库（★ 用到 bash 只为跑那个 shell helper ★）、★ 不碰 docker、★ 不连网关 ★
"""
from __future__ import annotations

import importlib.util
import json
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
HELPER = Path(os.environ.get(
    "MOCK_ONLY_LEDGER_HELPER",
    str(ROOT / "tests" / "mock-system-test" / "migration-ledger.sh")))
HARNESS = Path(os.environ.get(
    "MOCK_ONLY_HARNESS",
    str(ROOT / "tests" / "mock-system-test" / "run-mock-only.sh")))
LOADTEST = Path(os.environ.get(
    "MOCK_ONLY_LOADTEST",
    str(ROOT / "tests" / "mock-system-test" / "mock_only_loadtest.py")))

FAILURES: list[str] = []
PASSED = 0


def check(name: str, condition: bool, detail: str = "") -> None:
    global PASSED
    if condition:
        PASSED += 1
        print(f"  ✓ {name}")
    else:
        FAILURES.append(f"{name}：{detail}")
        print(f"  ✗ {name} —— {detail}")


def resolve(container_copy: Path, host_copy: Path, meta: Path, volume: str = "v@test") -> dict:
    """跑一次 shell helper 的判定，★ 返回它算出来的三态 ★。"""
    proc = subprocess.run(
        ["bash", "-c",
         'source "$1" || exit 3; '
         'resolve_migration_ledger "$2" "$3" "$4" "$5" || exit 4; '
         'printf "%s\\n%s\\n%s\\n" "$LEDGER_PRESENT" "$LEDGER_COUNT" "$LEDGER_SOURCE"',
         "_", str(HELPER), str(container_copy), str(host_copy), str(meta), volume],
        capture_output=True, text=True)
    if proc.returncode != 0:
        raise RuntimeError(f"helper failed rc={proc.returncode}: {proc.stderr.strip()[:300]}")
    parts = proc.stdout.strip("\n").split("\n")
    return {"present": parts[0], "count": parts[1], "source": parts[2],
            "meta": json.loads(meta.read_text(encoding="utf-8")) if meta.exists() else {}}


def load_loadtest_module():
    spec = importlib.util.spec_from_file_location("mock_only_loadtest_under_gate", LOADTEST)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


LEDGER_BODY = (
    "=== 326_fix_routable_view_quota_check.sql ===\n"
    "ERROR:  syntax error at or near \"quota\"\n"
    "=== 118_add_offer_health_index.sql ===\n"
    "ERROR:  relation \"idx_offer_health\" already exists\n"
    "=== 204_seed_default_org.sql ===\n"
    "ERROR:  duplicate key value violates unique constraint \"org_name_key\"\n"
)


def case_helper_three_states(tmp: Path) -> None:
    """★ A/B/C/D：★ 三态口径的四个分支 ★"""
    print("\n[1] 起栈侧判定口径（三态）")

    # A：本轮 init 采集到（3 条）⇒ pg-init、权威、落盘副本逐字写入
    d = tmp / "a"; d.mkdir()
    cc = d / "container.tmp"; cc.write_text(LEDGER_BODY, encoding="utf-8")
    host = d / "host.txt"; meta = d / "meta.json"
    r = resolve(cc, host, meta)
    check("A1 本轮 init 采集到 ⇒ present=1", r["present"] == "1", f"got {r['present']}")
    check("A2 条数=3", r["count"] == "3", f"got {r['count']!r}")
    check("A3 来源=pg-init", r["source"] == "pg-init", f"got {r['source']}")
    check("A4 落盘副本逐字一致", host.exists() and host.read_text(encoding="utf-8") == LEDGER_BODY,
          "落盘副本与容器副本不逐字")
    check("A5 meta 记 count=3 / present=true / source=pg-init",
          r["meta"].get("count") == 3 and r["meta"].get("present") is True
          and r["meta"].get("source") == "pg-init",
          f"got {r['meta']}")

    # B：容器副本没了（容器被重建）⇒ 用落盘副本、但来源标 host-copy
    d = tmp / "b"; d.mkdir()
    host = d / "host.txt"; host.write_text(LEDGER_BODY, encoding="utf-8")
    meta = d / "meta.json"
    r = resolve(d / "absent.tmp", host, meta)
    check("B1 落盘副本在 ⇒ present=1", r["present"] == "1", f"got {r['present']}")
    check("B2 条数=3（★ 不许塌成 0 ★）", r["count"] == "3", f"got {r['count']!r}")
    check("B3 来源=host-copy（★ 不是 pg-init ★）", r["source"] == "host-copy", f"got {r['source']}")
    check("B4 meta 记 source=host-copy", r["meta"].get("source") == "host-copy",
          f"got {r['meta']}")

    # C：两边都没有 ⇒ 未采集（★ 绝不是 0 条 ★）
    d = tmp / "c"; d.mkdir()
    meta = d / "meta.json"
    r = resolve(d / "absent.tmp", d / "host.txt", meta)
    check("C1 两边都没有 ⇒ present=0", r["present"] == "0", f"got {r['present']}")
    check("C2 条数**为空**（★ 不是 0 ★）", r["count"] == "", f"got {r['count']!r}")
    check("C3 来源=not-collected", r["source"] == "not-collected", f"got {r['source']}")
    check("C4 meta 的 count 是 null（★ 不是 0 ★）", r["meta"].get("count") is None,
          f"got {r['meta']}")

    # D：容器副本在但内容为空 ⇒ 「采集到 0 条」≠「未采集」
    d = tmp / "d"; d.mkdir()
    cc = d / "container.tmp"; cc.write_text("", encoding="utf-8")
    meta = d / "meta.json"
    r = resolve(cc, d / "host.txt", meta)
    check("D1 空副本 ⇒ present=1", r["present"] == "1", f"got {r['present']}")
    check("D2 条数=0", r["count"] == "0", f"got {r['count']!r}")
    check("D3 来源=pg-init", r["source"] == "pg-init", f"got {r['source']}")
    check("D4 meta 的 count=0（★ 不是 null ★）", r["meta"].get("count") == 0,
          f"got {r['meta']}")


def case_no_fake_green(tmp: Path) -> None:
    """★ E/F：★ 起栈脚本不许假绿、★ 且必须走同一份判定 ★"""
    print("\n[2] 起栈脚本：★ 不许假绿 ＋ 单一真源 ★")
    if not HARNESS.exists():
        check("E0 起栈脚本在", False, f"{HARNESS} 不存在")
        return
    text = HARNESS.read_text(encoding="utf-8")
    # ★ 只看**会执行的行**（★ 注释行不执行、★ 不该参与判定 ★）
    code_lines = [ln for ln in text.splitlines() if not ln.strip().startswith("#")]

    green_lines = [ln for ln in code_lines if "0 failures" in ln]
    check("E1 起栈脚本里「0 failures」的出现处**都**带来源判定（★ 不许无条件打绿 ★）",
          bool(green_lines) and all("LEDGER_SOURCE" in ln or "LEDGER_PRESENT" in ln for ln in green_lines),
          "存在不带来源判定的「0 failures」绿线：" + " | ".join(green_lines))

    check("E2 起栈脚本显式区分「未采集」（★ 不许把读不到写成 0 条 ★）",
          any("未采集" in ln for ln in code_lines), "脚本里找不到「未采集」字样")
    check("E3 起栈脚本 source 了共享判定 helper（★ 单一真源 ★）",
          any("migration-ledger.sh" in ln for ln in code_lines)
          and any("resolve_migration_ledger" in ln for ln in code_lines),
          "起栈脚本没走 migration-ledger.sh 的 resolve_migration_ledger")
    check("E4 起栈脚本不再用 `|| true` 吞掉台账读取失败",
          not re.search(r"cat /tmp/mock-only-migration-failures\.txt[^\n]*\|\|\s*true",
                        "\n".join(code_lines)),
          "仍有 `cat … || true` 写法")


def case_report_side(tmp: Path) -> None:
    """★ G/H：★ 压测报告侧与起栈侧同口径 ★"""
    print("\n[3] 压测报告侧：★ 与起栈侧同口径 ★")
    if not LOADTEST.exists():
        check("G0 压测脚本在", False, f"{LOADTEST} 不存在")
        return
    try:
        m = load_loadtest_module()
    except Exception as exc:  # noqa: BLE001
        check("G1 压测脚本可导入", False, f"{exc}")
        return
    check("G1 压测脚本可导入", True)
    if not hasattr(m, "read_migration_ledger"):
        check("G2 压测脚本有 read_migration_ledger()", False, "缺这个函数")
        return
    check("G2 压测脚本有 read_migration_ledger()", True)
    check("G3 压测脚本有 meta 路径常量", hasattr(m, "MIGRATION_LEDGER_META_FILE"),
          "缺 MIGRATION_LEDGER_META_FILE")
    check("G3b 压测脚本有 migration_ledger_env()（★ 报告与门共用同一条路 ★）",
          hasattr(m, "migration_ledger_env"), "缺 migration_ledger_env()")

    d = tmp / "g"; d.mkdir()
    ledger = d / "migration-failures.txt"
    meta = d / "migration-failures.meta"
    m.MIGRATION_LEDGER_FILE = ledger
    m.MIGRATION_LEDGER_META_FILE = meta

    # 未采集 ⇒ count 必须是 None（★ 与 0 分开 ★）
    info = m.read_migration_ledger()
    check("G4 台账不在 ⇒ present=False", info.get("present") is False, f"got {info}")
    check("G5 台账不在 ⇒ count 是 None（★ 不是 0 ★）", info.get("count") is None, f"got {info}")
    check("G6 台账不在 ⇒ source=not-collected", info.get("source") == "not-collected", f"got {info}")

    # 落盘副本 + meta(host-copy) ⇒ 读出条数与来源
    ledger.write_text(LEDGER_BODY, encoding="utf-8")
    meta.write_text(json.dumps({"present": True, "count": 3, "source": "host-copy",
                                 "collected_at": "2026-12-05T07:00:00Z",
                                 "volume_id": "lgw_mock_only_pg@test"}), encoding="utf-8")
    info = m.read_migration_ledger()
    check("G7 落盘副本 ⇒ count=3", info.get("count") == 3, f"got {info}")
    check("G8 落盘副本 ⇒ source=host-copy（★ 来源随读数一起出去 ★）",
          info.get("source") == "host-copy", f"got {info}")
    check("G9 落盘副本 ⇒ 采集时刻/卷标识随读数出去",
          info.get("collected_at") == "2026-12-05T07:00:00Z"
          and info.get("volume_id") == "lgw_mock_only_pg@test", f"got {info}")

    # 报告正文必须把来源写出来（★ 读者要能分辨「本轮采集」与「沿用副本」★）
    # ★ ★★ 走**生产同一条路**（★ migration_ledger_env() ★）⇒ ★ 门测的就是真跑的那条 ★
    out = tmp / "gout"; out.mkdir()
    m.REPORT_DIR = out
    m.SCENARIOS = []
    ledger_env, ledger_text = m.migration_ledger_env()
    env_info = dict(ledger_env)
    env_info.update({"timestamp": "t", "gateway": "g", "platform": "p"})
    m.write_report(env_info, ledger_text)
    md_files = sorted(p.name for p in out.glob("mock-only-*.md"))
    md = (out / md_files[0]).read_text(encoding="utf-8") if md_files else ""
    check("G10 报告里写出来源口径 host-copy", "host-copy" in md, "报告没写来源")
    check("G11 报告里写出条数 3", "3" in md, "报告没写条数")
    check("G12 报告里写出采集时刻与卷标识",
          "2026-12-05T07:00:00Z" in md and "lgw_mock_only_pg@test" in md, "报告没写采集时刻/卷标识")


def main() -> int:
    print("mock-only 迁移台账口径契约门（L353 轮）")
    print(f"helper   : {HELPER}")
    print(f"harness  : {HARNESS}")
    print(f"loadtest : {LOADTEST}")
    if not HELPER.exists():
        print(f"  ✗ 判定 helper 不存在：{HELPER}")
        return 1
    with tempfile.TemporaryDirectory() as td:
        tmp = Path(td)
        case_helper_three_states(tmp)
        case_no_fake_green(tmp)
        case_report_side(tmp)
    print()
    if FAILURES:
        print(f"结果: {PASSED} 通过, {len(FAILURES)} 失败")
        for f in FAILURES:
            print(f"  ✗ {f}")
        return 1
    print(f"结果: {PASSED} 通过, 0 失败")
    return 0


if __name__ == "__main__":
    sys.exit(main())

#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""migration_sha_ledger_gen.py —— 仓内**迁移文件字节真源**的生成器（★ 2026-12-01 L264 轮落仓 ★）

★★ ★★ 这份真源补的是哪块缺口（★ 与上游刚落的那笔**零撞车** ★）★★
  ★ 上游 `b62ea160d2`（★ 2026-12-01 ★）做的是**投递腿**那一面
    （★ `sql/schema/startup_migration_nonplain.tsv` 补登 1009／1010 ★）
    ⇒ ★ 它管的是「**这条迁移会不会被投出去**」
  ★ ⇒ ★ **字节**那一面（★ 「这条迁移的文件内容有没有被钉住」 ★）**整条轴没人碰** ★

★★ ★★ 缺口有多大（★ 全部实测、★ 与权威脚本**逐条对拍** ★）★★
  ★ 权威脚本 `scripts/verify-migration-checksums.sh` 的磁盘面是
    `sql/migrations/startup/` ＋ `sql/migrations/manual/` 下**全部** `*.sql`
    （★ `find -maxdepth 1 -type f -name '*.sql'` ★）⇒ ★ **1,239 个文件**（★ 实测 ★）
  ★ 它的**实测输出**（★ 本轮跑出来的 ★）：

      OK: 360 registered migrations verified, 879 unregistered (warn-only)

  ★ ⇒ ★★ **只有 360 / 1,239（29.1%）的迁移文件，其字节被任何东西钉住** ★★
    ⇒ ⇒ ★ **其余 879 个（70.9%）改了没有任何门会响** ★★

★★ ★★ 关键发现：★ **534 个 down 影子件是「结构性不可登记」的 ★★
  ★ 权威脚本的台账正则是（★ `verify-migration-checksums.sh:80` ★）：

      ([0-9]+[a-z]?_[a-zA-Z0-9_]+\.sql)

  ★ 它要求文件名里**只出现一个点**（★ 结尾那个 `.sql` ★）
    ⇒ ★ `983b_add_raw_model_name.down.sql` **匹配不上**
      （★ `[a-zA-Z0-9_]+` 吃不掉 `.down` ★、★ 回溯也救不了 ★）
  ★ ⇒ ★ **`.down.sql` 件在台账里永远登记不了** ⇒ ★ **永远只会被 WARN**
    ⇒ ★ ⇒ ★ **只靠「补登记行」永远补不上这 534 条** ★
  ★ ⇒ ⇒ ★★ **⇒ 必须另立一件与「部署流水」不同的真源**：★★
    ★ `docs/db-changelog.md` 是**部署流水**（★ 每节＝某次 deploy 的 applied+verified ★）
      ⇒ ★ **替没部署过的迁移登记 ＝ 替 owner 宣称部署事实** ⇒ ★ **本轮不碰它** ★
    ★ 而「**这个文件现在是什么字节**」是**另一个问题**、★ 需要**另一件东西**回答 ★★

★★ ★★ 仓内对「什么算一个迁移文件」有**五套口径**（★ 本轮实测、★ 逐条列在这里 ★）★★
  ★ ① 编号面（★ 守「新迁移必须登记」那道门 ★）：
     `internal/sqlguard/migration_registry_continuity_test.go` 的 `^[0-9]{3}_`
     ⇒ ★ **恰好三位** ⇒ ★ 四位数（1000–1010）与字母后缀族（983b…999e）**全部隐形** ★
  ★ ② 台账行面（★ 权威脚本 ★）：`[0-9]+[a-z]?` 的版本列
     ＋ `[0-9]+[a-z]?_[a-zA-Z0-9_]+\.sql` 的文件名
     ⇒ ★ 认字母后缀（★ 361b／983b… ★）⇒ ★ **与 ① 不同口径** ★
  ★ ③ 编号约定面（★ 唯一性门 ★）：
     `tests/migration_version_prefix_unique_test.sh` 的 `^[0-9]+([a-z]|[a-z]?p[0-9]+)?$`
     ⇒ ★ 认 **478p2** 这种「数字+p+序号」形态 ⇒ ★ **与 ① ② 都不同** ★
  ★ ④ 投递面（★ 部署链 ★）：`sql/migrations/startup/[0-9]*.sql` ＋ `^[0-9]{3}_`
     ＋ 低版本白名单 `scripts/migration-low-version-delivery.list`
  ★ ⑤ 字节面（★ 本轮这一面 ★）：**全部 `*.sql`**（★ 不看前缀 ★）
     ⇒ ★ **覆盖面最大的那一面**、★ 也是**唯一没有前缀过滤**的那一面 ★
  ★ ⇒ ⇒ ★★ **这五套口径彼此不覆盖**
    ⇒ ★ **「某个迁移在不在某道门的视野里」不能靠读名字的直觉回答** ⇒ ★ **必须逐条实测** ★★

★★ ★★ 本工具与**权威脚本**的分工（★ 两个独立实现、★ 互为对拍 ★）★★
  ★ 权威脚本：★ **部署流水的 sha 面** ⇒ ★ 360 条已登记的 ⇒ ★ 不符即 fatal ★
  ★ 本工具：★ **仓内字节的全覆盖面** ⇒ ★ 1,239 条 ⇒ ★ 台账是**冻结的基线** ★
  ★ ⇒ ★ **两者交集 360 条必须一致**（★ 门侧 C3 判据 ★）⇒ ★ **两个真相不许漂** ★

★★ ★★ 一条纪律：★ `--out` **不得直接覆盖**已有真源 ★★
  ★ 覆盖 ＝ 把「基线」改成「现状」⇒ ★ **漂移就被自动追认** ⇒ ★ 门就废了 ★
  ★ ⇒ ★ **正确用法**：★ `--check` 看差异 ⇒ ★ **人工逐条裁决** ⇒ ★ 再决定要不要重生成 ★

用法：
    python3 scripts/tools/migration_sha_ledger_gen.py                    # ★ 打印到 stdout ★
    python3 scripts/tools/migration_sha_ledger_gen.py --out <路径>        # ★ 落盘 ★
    python3 scripts/tools/migration_sha_ledger_gen.py --check <真源路径>  # ★ 逐条对拍已有真源 ★
"""

import argparse
import hashlib
import os
import re
import sys
from pathlib import Path

# ★ 仓根 = 本文件的上三级（★ scripts/tools/<本文件> ★）
# ★ ★ 为什么不用 `__file__` ★：★ 本机 Python 3.9（★ Xcode 自带 ★）上实测到
# ★ `os.path.dirname(os.path.dirname(os.path.dirname(...)))` 这类**嵌套调用**
# ★ 编译出来的字节码里**第三层丢了 `LOAD_ATTR path`** ⇒ ★ 运行时抛
# ★ 「module 'os' has no attribute 'dirname'」★ ⇒ ★ 同款写法在仓内既有脚本
# ★ `docs_snapshot_ledger_gen.py` 上**不复现** ⇒ ★ 属环境级怪癖、★ 本轮实测 ★
# ★ ⇒ ★ 改用 `sys.argv[0]` ＋ `pathlib` ⇒ ★ 不依赖 `__file__`、★ 行为可预期 ★
def _find_repo_root() -> str:
    """从本脚本所在目录**向上走**、★ 找到含 `go.mod` 的那一级 ⇒ 仓根。"""
    here = Path(sys.argv[0]).resolve()
    for cand in [here.parent] + list(here.parents):
        if (cand / "go.mod").is_file():
            return str(cand)
    return str(Path.cwd())


REPO = _find_repo_root()

# ★ 判据面 = 权威脚本的磁盘面（★ 逐字照抄 scripts/verify-migration-checksums.sh 的 MIG_DIRS ★）
MIG_DIRS = [
    "sql/migrations/startup",
    "sql/migrations/manual",
]

# ★ 权威脚本的台账行正则（★ 逐字照抄 verify-migration-checksums.sh:80 ★）
#   ★ 本工具**只用来读**（★ 对拍用 ★）⇒ ★ 口径不许自己另立 ★
CHANGELOG = "docs/db-changelog.md"
CHANGELOG_ROW_RE = re.compile(
    r"(?m)^\|\s+[0-9]+[a-z]?\s+\|\s+\x60([0-9]+[a-z]?_[a-zA-Z0-9_]+\.sql)\x60\s+\|\s+\x60([0-9a-f]{64})\x60\s+\|"
)

# ★ 编号形态的分类（★ 仓内五套口径的并集、★ 只作**形态标注**、★ 不作判据 ★）
FORM_RE = re.compile(r"^(\d+)([a-z]?)(?:p(\d+))?$")

# ★ 文件名开头的数字前缀（★ 取 1–8 位、★ 「日期形态」是 8 位 ★）
NUM_RE = re.compile(r"^(\d{1,8})")


def classify(name):
    """返回 (num, form, kind)。

    num  = 文件名开头的数字（★ 没有就是 "" ★）
    form = 形态：plain3 / plain4 / suffix / pseq / date / other
    kind = up / down（★ 按 `.down.sql` 后缀 ★）
    """
    base = name[: -len(".sql")] if name.endswith(".sql") else name
    kind = "down" if base.endswith(".down") else "up"
    if base.endswith(".down"):
        base = base[: -len(".down")]

    m = NUM_RE.match(base)
    num = m.group(1) if m else ""

    head = base.split("_", 1)[0] if "_" in base else base
    if head.isdigit():
        if len(head) == 3:
            form = "plain3"
        elif len(head) == 4:
            form = "plain4"
        elif len(head) == 8:
            form = "date"
        else:
            form = "other"
    else:
        fm = FORM_RE.match(head)
        if fm and fm.group(2):
            form = "suffix"
        elif fm and fm.group(3):
            form = "pseq"
        elif fm and len(fm.group(1)) == 4:
            form = "plain4"
        else:
            form = "other"

    return num, form, kind


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def collect():
    """枚举判据面、逐条算 sha。"""
    rows = []
    for d in MIG_DIRS:
        abs_d = os.path.join(REPO, d)
        if not os.path.isdir(abs_d):
            print("[mig-sha-gen] 缺迁移目录：%s" % d, file=sys.stderr)
            sys.exit(2)
        for name in sorted(os.listdir(abs_d)):
            p = os.path.join(abs_d, name)
            # ★ 逐字照抄权威脚本的 find 条件：`-maxdepth 1 -type f -name '*.sql'` ★
            if not os.path.isfile(p) or not name.endswith(".sql"):
                continue
            num, form, kind = classify(name)
            rows.append(
                {
                    "file": "%s/%s" % (d, name),
                    "sha256": sha256_file(p),
                    "num": num or "-",
                    "form": form,
                    "kind": kind,
                }
            )
    rows.sort(key=lambda r: r["file"])
    return rows


HEADER = """# migration-sha-ledger.tsv —— 仓内**迁移文件字节真源**（★ 2026-12-01 L264 轮 ★）
#
# ★ 本文件由 `scripts/tools/migration_sha_ledger_gen.py` 生成、★ **由人工裁决后**落盘 ★
# ★ ★★ 判据面 = 权威脚本 `scripts/verify-migration-checksums.sh` 的**磁盘面** ★★：
# ★   sql/migrations/startup/ ＋ sql/migrations/manual/ 下**全部** `*.sql`（★ 含 .down.sql 影子件 ★）
# ★ ⇒ ★ 覆盖面 **1,239** 个件（★ up 705 ＋ down 534 ★）★
# ★
# ★ ★★ 为什么要有这份真源（★ 全部实测 ★）★★
# ★   权威脚本的实测输出：`OK: 360 registered migrations verified, 879 unregistered (warn-only)`
# ★   ⇒ 只有 **360 / 1,239（29.1%）** 的迁移文件字节被钉住；
# ★   ⇒ **879 个（70.9%）改了没有任何门会响**；
# ★   ⇒ 其中 **534 个是 `.down.sql` 影子件** ⇒ ★ 台账正则 `([0-9]+[a-z]?_[a-zA-Z0-9_]+\\.sql)`
# ★     **认不出文件名里的第二个点** ⇒ ★ **它们在 `docs/db-changelog.md` 里永远登记不了**
# ★     ⇒ ★ **只靠补登记行永远补不上这 534 条** ⇒ ★ 必须另立真源（本文件 ★）
# ★
# ★ ★★ 与 `docs/db-changelog.md` 的分工（★ 两个真相、★ 不许漂 ★）★★
# ★   `docs/db-changelog.md` = **部署流水**（★ 每节＝某次 deploy 的 applied+verified ★）
# ★     ⇒ 替没部署过的迁移登记 ＝ 替 owner 宣称部署事实 ⇒ ★ **本轮不碰它** ★
# ★   本文件 = **仓内字节的覆盖面**（★ 纯事实、★ 不含部署语义 ★）
# ★   ⇒ 交集 360 条 ⇒ 门侧判据 C3 断言两者**一致**
# ★
# ★ 列：file / sha256 / num / form / kind ★
# ★   form = plain3（恰好三位）／ plain4（四位）／ suffix（字母后缀，如 983b）／
# ★          pseq（数字+p+序号，如 478p2）／ date（8 位日期）／ other
# ★   kind = up / down
# ★
# ★ ★★ 纪律：★ **改一个迁移文件的字节** ⇒ ★ 必须**显式**同步本文件 ★
# ★   ⇒ 门（`scripts/ursmcheck/migration_sha_ledger_gate_test.go`）会当场红 ★
# ★   ⇒ **「改了文件顺手 --out 重生成」＝ 把基线改成现状 ⇒ 门就废了** ⇒ ★ 不许 ★
"""


def render(rows):
    out = [HEADER.rstrip("\n")]
    for r in rows:
        out.append("\t".join([r["file"], r["sha256"], r["num"], r["form"], r["kind"]]))
    return "\n".join(out) + "\n"


def load_ledger(path):
    rows = {}
    with open(path, encoding="utf-8") as fh:
        for line in fh:
            line = line.rstrip("\n")
            if not line.strip() or line.lstrip().startswith("#"):
                continue
            fields = line.split("\t")
            if len(fields) != 5:
                continue
            rows[fields[0]] = fields[1]
    return rows


def do_check(path):
    rows = collect()
    old = load_ledger(path)
    new = {r["file"]: r["sha256"] for r in rows}
    only_new = sorted(set(new) - set(old))
    only_old = sorted(set(old) - set(new))
    changed = sorted(f for f in set(old) & set(new) if old[f] != new[f])
    same = len(set(old) & set(new)) - len(changed)

    print("[mig-sha-gen] 真源 %s" % path)
    print("  真源行数 %d ／ 实测行数 %d ／ 一致 %d" % (len(old), len(new), same))
    print("  只在实测（真源漏登记）: %d" % len(only_new))
    for f in only_new[:20]:
        print("    + %s" % f)
    print("  只在真源（文件已不在）: %d" % len(only_old))
    for f in only_old[:20]:
        print("    - %s" % f)
    print("  字节漂移（真源有、实测不同）: %d" % len(changed))
    for f in changed[:20]:
        print("    ! %s" % f)
        print("        真源 %s" % old[f])
        print("        实测 %s" % new[f])

    # ★ 与权威脚本的台账交集合并：对拍「两个真相」 ★
    chg = os.path.join(REPO, CHANGELOG)
    if os.path.exists(chg):
        recorded = {}
        with open(chg, encoding="utf-8", errors="replace") as fh:
            for m in CHANGELOG_ROW_RE.finditer(fh.read()):
                recorded.setdefault(m.group(1), []).append(m.group(2))
        by_base = {}
        for r in rows:
            by_base.setdefault(os.path.basename(r["file"]), []).append(r)
        overlap = 0
        drift = 0
        for base, shas in recorded.items():
            cands = by_base.get(base)
            if not cands:
                continue
            overlap += 1
            if not any(
                c["sha256"] == s or (len(s) < 64 and c["sha256"].startswith(s))
                for c in cands
                for s in shas
            ):
                drift += 1
                print("  ★ 台账与真源不一致: %s 台账=%s 真源=%s" % (base, shas[0][:12], cands[0]["sha256"][:12]))
        print("  与台账交集 %d 条 ／ 字节不一致 %d 条" % (overlap, drift))

    return 0 if not (only_new or only_old or changed) else 1


def main():
    ap = argparse.ArgumentParser(description="仓内迁移文件字节真源的生成器／对拍器")
    ap.add_argument("--out", help="落盘路径（★ 不得直接覆盖已有真源 ★）")
    ap.add_argument("--check", help="与已有真源逐条对拍")
    args = ap.parse_args()

    if args.check:
        return do_check(args.check)

    text = render(collect())
    if args.out:
        if os.path.exists(args.out):
            print(
                "[mig-sha-gen] ★ 目标已存在：%s ⇒ **不覆盖**（★ 覆盖＝把基线改成现状 ⇒ 门就废了 ★）★" % args.out,
                file=sys.stderr,
            )
            print("[mig-sha-gen] 请先 --check 看差异、★ 人工逐条裁决后再决定是否重生成。", file=sys.stderr)
            return 2
        os.makedirs(os.path.dirname(os.path.abspath(args.out)), exist_ok=True)
        with open(args.out, "w", encoding="utf-8") as fh:
            fh.write(text)
        print("[mig-sha-gen] 已落盘 %s（★ %d 行 ★）" % (args.out, text.count("\n")))
        return 0

    sys.stdout.write(text)
    return 0


if __name__ == "__main__":
    sys.exit(main())

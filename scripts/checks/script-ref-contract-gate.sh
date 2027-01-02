#!/usr/bin/env bash
# =====================================================================
# scripts/checks/script-ref-contract-gate.sh — G8「脚本引用存在性」契约门
#
# 判据：
#   1. 扫描面 = Makefile / 根级 *.mk / 根级 *.sh / scripts/**/*.sh
#      （跳过 vendor、node_modules、__pycache__、archive、.git；
#        跳过 *.test.sh 与 *_test.sh —— 夹具测试内含故意构造的断链样本）。
#   2. 抽取非注释行里对 (scripts|tools)/... 下 .sh/.py/.mk/.js/.cjs 的引用，
#      以及 Makefile.<name> 引用（按完整扩展名边界匹配：scripts/x.json、
#      scripts/.foo.sha256 不算命中）；只在 token 起始处匹配仓库根相对路径。
#   3. 引用按「引用文件所在目录」或「仓库根」解析：两处都不存在 = 断链。
#   4. 断链必须逐条登记在 scripts/checks/script-ref-contract.allowlist
#      （格式：<相对仓库根的路径>  # <原因>，原因必填）：
#      · 未登记的断链 ⇒ FAIL（新增断链）
#      · 白名单里已不再断链的条目 ⇒ FAIL（陈旧条目必须删——棘轮只降不升）
#      · 白名单条目缺原因 ⇒ FAIL
#
# 用法：
#   bash scripts/checks/script-ref-contract-gate.sh [--root DIR]
# 退出码：0 = PASS；1 = FAIL；2 = 用法/环境错误（量具自身坏了）。
# =====================================================================
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
while [ $# -gt 0 ]; do
  case "$1" in
    --root)
      [ $# -ge 2 ] || { echo "usage: script-ref-contract-gate.sh [--root DIR]" >&2; exit 2; }
      ROOT="$(cd "$2" 2>/dev/null && pwd)" || { echo "script-ref-contract: ABORT root not found: $2" >&2; exit 2; }
      shift 2
      ;;
    -h|--help)
      sed -n '2,21p' "$0"
      exit 0
      ;;
    *)
      echo "unknown option: $1" >&2
      exit 2
      ;;
  esac
done

if ! command -v python3 >/dev/null 2>&1; then
  echo "script-ref-contract: ABORT (python3 not found in PATH)" >&2
  exit 2
fi

exec python3 - "$ROOT" <<'PY'
import os
import re
import sys

root = os.path.abspath(sys.argv[1])
allow_path = os.path.join(root, "scripts", "checks", "script-ref-contract.allowlist")

SKIP_DIRS = {"vendor", "node_modules", "__pycache__", "archive", ".git"}
# 只在 token 起始处匹配仓库根相对路径（可选 ./ 或 ../ 前缀）：
#   · 排除 /opt/scripts/...、~/.agents/.../scripts/...、maestro/tools/...、
#     ../ai-native-maintain/scripts/...、ai-native-tools/envs/... 这类外部/他仓路径；
#   · 变量前缀路径（$X/scripts/...，多为运行期解包/临时路径）不计入。
REF_RE = re.compile(
    r"(?<![A-Za-z0-9_./~$-])(?:\.\.?/)?(?:scripts|tools)/[A-Za-z0-9_./-]+\.(?:sh|py|mk|js|cjs)(?![A-Za-z0-9_.-])"
)
# `make -f Makefile.release` 这类引用同样要存在（maintain/installer 的断链形态）。
MF_RE = re.compile(
    r"(?<![A-Za-z0-9_./~$-])(?:\.\.?/)?(?:[A-Za-z0-9_.-]+/)*Makefile\.[A-Za-z0-9_.-]+"
)


def is_test_script(name):
    return name.endswith(".test.sh") or name.endswith("_test.sh")


def strip_comment(line):
    """'#' at line start or after whitespace begins a comment (Makefile / shell alike)."""
    for i, ch in enumerate(line):
        if ch == "#" and (i == 0 or line[i - 1] in " \t"):
            return line[:i]
    return line


def scan_files():
    files = []
    mk = os.path.join(root, "Makefile")
    if os.path.isfile(mk):
        files.append(mk)
    for name in sorted(os.listdir(root)):
        full = os.path.join(root, name)
        if not os.path.isfile(full):
            continue
        if name.endswith(".mk") or (name.endswith(".sh") and not is_test_script(name)):
            files.append(full)
    scripts = os.path.join(root, "scripts")
    if os.path.isdir(scripts):
        for dp, dn, fn in os.walk(scripts):
            dn[:] = sorted(d for d in dn if d not in SKIP_DIRS)
            for f in sorted(fn):
                # *.test.sh / *_test.sh 是夹具测试（内含故意构造的断链样本）⇒ 不进契约门扫描面
                if f.endswith(".sh") and not is_test_script(f):
                    files.append(os.path.join(dp, f))
    return files


def load_allowlist():
    entries = {}
    bad_lines = []
    if not os.path.isfile(allow_path):
        return entries, bad_lines
    with open(allow_path, encoding="utf-8", errors="replace") as fh:
        for lineno, raw in enumerate(fh, 1):
            line = raw.strip()
            if not line or line.startswith("#"):
                continue
            if "#" not in line:
                bad_lines.append((lineno, line, "missing reason after #"))
                continue
            path_part, reason = line.split("#", 1)
            path_part = path_part.strip()
            reason = reason.strip()
            if not path_part or not reason:
                bad_lines.append((lineno, line, "empty path or reason"))
                continue
            entries[path_part] = (lineno, reason)
    return entries, bad_lines


def main():
    files = scan_files()
    if not files:
        print(
            "script-ref-contract: ABORT (scan surface is empty; root=%s)" % root,
            file=sys.stderr,
        )
        return 2

    missing = {}
    refs_total = 0
    for f in files:
        try:
            with open(f, encoding="utf-8", errors="replace") as fh:
                lines = fh.read().splitlines()
        except OSError as exc:
            print(
                "script-ref-contract: ABORT cannot read %s: %s" % (f, exc),
                file=sys.stderr,
            )
            return 2
        for lineno, raw in enumerate(lines, 1):
            code = strip_comment(raw)
            if not code.strip():
                continue
            for rx in (REF_RE, MF_RE):
                for m in rx.finditer(code):
                    ref = m.group(0)
                    if ref.startswith("./"):
                        ref = ref[2:]
                    refs_total += 1
                    c1 = os.path.normpath(os.path.join(os.path.dirname(f), ref))
                    c2 = os.path.normpath(os.path.join(root, ref))
                    if os.path.exists(c1) or os.path.exists(c2):
                        continue
                    missing.setdefault(ref, []).append(
                        "%s:%d" % (os.path.relpath(f, root), lineno)
                    )

    allow, bad_lines = load_allowlist()
    failures = []

    for lineno, line, why in bad_lines:
        failures.append("allowlist line %d malformed (%s): %s" % (lineno, why, line))

    for ref in sorted(missing):
        if ref in allow:
            continue
        locs = missing[ref]
        failures.append("dangling reference: %s  (referenced at %s)" % (ref, ", ".join(locs)))

    for ref in sorted(allow):
        if ref not in missing:
            lineno, _reason = allow[ref]
            failures.append(
                "stale allowlist entry (line %d): %s now exists or is no longer referenced"
                % (lineno, ref)
            )

    if failures:
        for msg in failures:
            print("FAIL: " + msg, file=sys.stderr)
        print(
            "script-ref-contract: FAIL (files=%d refs=%d missing=%d allowlisted=%d)"
            % (len(files), refs_total, len(missing), len(allow))
        )
        return 1

    print(
        "script-ref-contract: PASS (files=%d refs=%d missing=%d allowlisted=%d)"
        % (len(files), refs_total, len(missing), len(allow))
    )
    return 0


sys.exit(main())
PY

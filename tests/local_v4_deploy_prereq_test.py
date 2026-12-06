#!/usr/bin/env python3
"""★ 本地 v4 部署路径的**部署前提契约门**（★ 2026-12-06 L376 轮 ★）。

★ 为什么要有这道门：★
★ L373 轮把「脚本第 3 步（部署）本机不可验」那句逐条拆开实测 ⇒ ★ 坐实了四条
★ 不同性质的前提，其中两条是**会在首次部署时真炸**的：
★   ① **四个 bind 源目录不存在时 docker 会建成 root:root** ⇒ 而镜像跑在非 root 的
★      appuser ⇒ ⇒ **首次部署即 permission denied**（★ LLM_GATEWAY_LOG_FILE 正落在
★      其中之一 ★）；
★   ② **compose 把口令原样拼进 DSN** ⇒ 而 pgx 走 url.Parse ⇒ ⇒ 口令里的裸
★      @ / / / # 会把 host 段错切。
★ ⇒ L376 轮在 `scripts/local-v4-build.sh` 里修了这两条 ⇒ ★ 但「修法在不在、
★ ★ 顺序对不对、★ 两边（脚本 ↔ compose）对不对得上」**此前没有任何门守着** ★
★   （★ 改脚本而忘了改 compose 的 bind 目录名 ⇒ ★ 目录建了、★ 容器照样写不进去 ★）
★
★ 本门守住五件事：★
★   ① **口令编码在 compose 调用之前**（★ 且在 `:?` 非空检查之后 ★）★
★   ② **四个 bind 目录在 compose 调用之前就被建好**（★ 顺序反了 ⇒ ★ 容器起来后
★      才建目录、★ 首个请求就 permission denied ★）★
★   ③ **脚本的目录清单 ＝ compose 的 bind 清单**（★ 两边漂移 ⇒ ★ 门红 ★）★
★   ④ **部署目标没漂**（★ 仍然是那条 compose 文件的 `up -d` ★）★
★   ⑤ **负控**：★ 改坏脚本（★ 去掉编码／去掉 mkdir／改一个目录名 ★）⇒ 对应判据
★      必须翻红（★ 证明门有牙、★ 不是恒绿门 ★）★
★
★ 零外部依赖：★ 纯 python3 标准库；★ 不调 docker、不跑 go build、不起容器。
"""
from __future__ import annotations

import os
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = Path(os.environ.get(
    "LOCAL_V4_DEPLOY_SCRIPT",
    str(ROOT / "scripts" / "local-v4-build.sh")))
COMPOSE = Path(os.environ.get(
    "LOCAL_V4_DEPLOY_COMPOSE",
    str(ROOT / "docker-compose.v4-local.yml")))

# ★ compose 的四个 bind 源目录（★ 契约要求两边一致 ★）
EXPECTED_DIRS = ("attachments", "raw-logs", "logs", "backups")

FAILURES: list[str] = []
PASSED = 0


def fail(msg: str) -> None:
    FAILURES.append(msg)


def ok(msg: str) -> None:
    global PASSED
    PASSED += 1
    print(f"  ok   {msg}")


def compose_bind_dirs(compose_text: str) -> list[str]:
    """取 compose 里所有 bind 源目录的**基名**（★ 按出现顺序 ★）。"""
    out: list[str] = []
    for m in re.finditer(r'-\s*"\$\{HOME\}/([^":]+):([^"]+)"', compose_text):
        out.append(m.group(1).rstrip("/").split("/")[-1])
    return out


def script_dir_list(script_text: str) -> list[str] | None:
    """取脚本里建目录那个 for 循环的清单（★ 形如 `for __d in a b c; do` ★）。"""
    for m in re.finditer(r'for\s+__d\s+in\s+([A-Za-z0-9_\-\s]+);', script_text):
        return m.group(1).split()
    return None


def script_compose_up_index(script_text: str) -> int:
    """★ 找**真正那条** compose up 调用（★ 注释行里也写着同一串、★ 不能算 ★）。"""
    for i, line in enumerate(script_text.split("\n")):
        if line.lstrip().startswith("#"):
            continue
        if re.search(r'docker\s+compose\s+-f\s+docker-compose\.v4-local\.yml\s+up\s+-d', line):
            return i
    return -1


def case_password_encoding(script_text: str) -> None:
    """C1：★ 口令必须在 compose 调用**之前**被 percent-encode ★。"""
    up = script_compose_up_index(script_text)
    if up < 0:
        fail("★ 脚本里找不到 `docker compose -f docker-compose.v4-local.yml up -d` ★")
        return
    lines = script_text.split("\n")
    encode_at = [i for i, l in enumerate(lines)
                 if "urllib.parse.quote" in l and "sys.argv[1]" in l]
    if not encode_at:
        fail("★ 脚本里没有对口令做 percent-encode（★ urllib.parse.quote ★）★")
        return
    if min(encode_at) > up:
        fail("★ 口令的 percent-encode 排在 compose 调用**之后**（★ 顺序反了 ★）★")
        return
    require_at = [i for i, l in enumerate(lines)
                  if "LLM_GATEWAY_DB_PASSWORD:?" in l]
    if not require_at:
        fail("★ 脚本里找不到 LLM_GATEWAY_DB_PASSWORD 的 `:?` 非空检查 ★")
        return
    if max(require_at) > min(encode_at):
        fail("★ percent-encode 排在 `:?` 非空检查**之前**（★ 那样检查的是编码后的值 ★）★")
        return
    # ★★ L377 轮补的漏洞：★ 「算了编码」≠「compose 读到的是编码后的值」★★
    # ★ 漏掉 export 这一步时、★ compose 拿到的仍是**未编码的原文** ⇒ ★ 而门照样绿
    # ⇒ ★ 必须断言「编码结果被**同名 export** 回 compose 能读到的那个变量」。
    export_at = [i for i, l in enumerate(lines)
                 if not l.lstrip().startswith("#")
                 and re.match(r'\s*export\s+LLM_GATEWAY_DB_PASSWORD\s*=', l)]
    if not export_at:
        fail("★ 脚本没有把编码后的口令 export 回 LLM_GATEWAY_DB_PASSWORD"
             "（★ compose 读到的是**未编码**的原文、★ 编码白做 ★）★")
        return
    if not any("__enc_pwd" in lines[i] for i in export_at):
        fail("★ export 的右值不是编码结果变量（★ export 的是原文 ⇒ 编码白做 ★）★")
        return
    if min(export_at) < min(encode_at):
        fail("★ export 排在 percent-encode **之前**（★ 顺序反了 ★）★")
        return
    if max(export_at) > up:
        fail("★ export 排在 compose 调用**之后**（★ compose 读不到 ★）★")
        return
    ok("C1：★ 口令在 `:?` 检查之后、★ compose 调用之前被 percent-encode 并 export 回同一变量名 ★")


def case_bind_dirs_created(script_text: str) -> None:
    """C2：★ 四个 bind 目录必须在 compose 调用之前建好 ★。"""
    up = script_compose_up_index(script_text)
    if up < 0:
        fail("★ 脚本里找不到 compose 的 up 调用 ★")
        return
    lines = script_text.split("\n")
    mkdir_at = [i for i, l in enumerate(lines)
                if re.search(r'\bmkdir\s+-p\b', l) and "__p" in l]
    if not mkdir_at:
        fail("★ 脚本里没有建 bind 目录的 mkdir -p ★")
        return
    if max(mkdir_at) > up:
        fail("★ 建 bind 目录的步骤排在 compose 调用**之后**（★ 顺序反了 ★）★")
        return
    ok("C2：★ 四个 bind 目录在 compose 调用之前被建好 ★")


def case_script_matches_compose(script_text: str, compose_text: str) -> None:
    """C3：★ 脚本的目录清单 ＝ compose 的 bind 清单 ★。"""
    got_script = script_dir_list(script_text)
    got_compose = compose_bind_dirs(compose_text)
    if not got_script:
        fail("★ 脚本里找不到建目录的 for 循环清单 ★")
        return
    if sorted(got_script) != sorted(EXPECTED_DIRS):
        fail("★ 脚本的目录清单 ＝ %s、★ 期望 ＝ %s ★" % (got_script, list(EXPECTED_DIRS)))
        return
    if sorted(got_compose) != sorted(EXPECTED_DIRS):
        fail("★ compose 的 bind 源目录 ＝ %s、★ 期望 ＝ %s ★" % (got_compose, list(EXPECTED_DIRS)))
        return
    if sorted(got_script) != sorted(got_compose):
        fail("★ 两边对不上：★ 脚本 ＝ %s、★ compose ＝ %s ★" % (got_script, got_compose))
        return
    ok("C3：★ 脚本清单 ＝ compose 清单 ＝ %s ★" % (list(EXPECTED_DIRS),))


def case_deploy_target(script_text: str) -> None:
    """C4：★ 部署目标没漂 ★。"""
    if script_compose_up_index(script_text) < 0:
        fail("★ 脚本不再用 docker-compose.v4-local.yml 部署（★ 部署目标漂了 ★）★")
        return
    ok("C4：★ 部署目标仍是 docker-compose.v4-local.yml 的 `up -d` ★")


def case_negative_control(script_text: str, compose_text: str) -> None:
    """C5：★ 负控：★ 改坏脚本 ⇒ 对应判据必须翻红（★ 且红在**那一条**判据上 ★）。"""
    def flipped(before: int, expect_kw: str, label: str) -> None:
        new_msgs = FAILURES[before:]
        if not new_msgs:
            fail("★ 负控%s：★ 改坏后判据仍绿（★ 门没牙 ★）★" % label)
            return
        if not any(expect_kw in m for m in new_msgs):
            fail("★ 负控%s：★ 翻红了、★ 但红在别的判据上（★ %s ★）★" % (label, "；".join(new_msgs)))
            return
        del FAILURES[before:]
        ok("C5%s：★ 改坏 ⇒ 对应判据翻红 ★" % label)

    # ① 去掉 percent-encode ⇒ C1 必须红
    before = len(FAILURES)
    case_password_encoding(script_text.replace("urllib.parse.quote", "NOT_A_QUOTE"))
    flipped(before, "percent-encode", "①")

    # ①b ★ L377 轮补的负控：★ 去掉 export ⇒ C1 必须红（★ 且红在 export 那一句上 ★）
    # ★ 没有这条负控时、★ 「算了编码但没 export」是门照样绿的**恒绿漏洞** ★
    before = len(FAILURES)
    _broken_export = "\n".join(
        l for l in script_text.split("\n")
        if not re.match(r'\s*export\s+LLM_GATEWAY_DB_PASSWORD\s*=', l))
    case_password_encoding(_broken_export)
    flipped(before, "export", "①b")

    # ② 去掉 mkdir ⇒ C2 必须红
    before = len(FAILURES)
    case_bind_dirs_created(re.sub(r'\bmkdir\s+-p\b', 'mkdir -x', script_text))
    flipped(before, "mkdir", "②")

    # ③ 改一个目录名 ⇒ C3 必须红（★ 两边漂移检测 ★）
    before = len(FAILURES)
    case_script_matches_compose(
        script_text.replace("attachments raw-logs logs backups",
                            "attachments raw-logs logs attachments"), compose_text)
    flipped(before, "目录清单", "③")

    # ④ 改 compose 的 bind 清单 ⇒ C3 必须红
    before = len(FAILURES)
    case_script_matches_compose(
        script_text,
        compose_text.replace("/backups:/var/lib/llm-gateway/backups",
                             "/backup:/var/lib/llm-gateway/backup"))
    flipped(before, "bind 源目录", "④")


def main() -> int:
    print("★ 本地 v4 部署路径 —— 部署前提契约门")
    print(f"  script  : {SCRIPT}")
    print(f"  compose : {COMPOSE}")
    try:
        script_text = SCRIPT.read_text(encoding="utf-8")
        compose_text = COMPOSE.read_text(encoding="utf-8")
    except OSError as e:
        print(f"★ 读文件失败：★ {e} ★", file=sys.stderr)
        return 1

    case_password_encoding(script_text)
    case_bind_dirs_created(script_text)
    case_script_matches_compose(script_text, compose_text)
    case_deploy_target(script_text)
    case_negative_control(script_text, compose_text)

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

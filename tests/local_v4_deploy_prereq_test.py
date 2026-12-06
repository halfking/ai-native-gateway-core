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
★ ★★★ L381 轮再加三条（★ owner 显式授权的「部署前可达性预检」那一项 ★）★★★：
★   ⑥ **C6**：★ `scripts/local-v4-preflight.sh` 存在、★ 是 bash 脚本、★ 可执行、★
★      set -euo pipefail、★ 且被 `scripts/local-v4-build.sh` 在 **compose up 之前**
★      **真正调用**（★ 顺序反了 ⇒ ★ 预检形同虚设 ★）★
★   ⑦ **C7**：★ 预检脚本里**四条前提逐条都有**可识别的检查（★ 外部网络
★      acc-local-net / shared-infra、★ pg 网络可达性、★ nbjl-redis、★ bind 目录
★      权限 ★）⇒ ★ 且**阻塞项与降级项被区分开**（★ 降级项**不得**导致非零退出 ★）
★      ⇒ ★ 本门用**假 docker**（★ 桩 ★）把预检真跑一遍 ⇒ ★ 判据是**行为**的、★
★      不是只看源码长什么样 ★
★   ⑧ **C8**：★ **负控**：★ 改坏预检脚本（★ 去掉其中一条检查／★ 把降级项改成
★      阻塞 ★）⇒ 对应判据必须翻红（★ 证明门有牙 ★）★
★
★ 零外部依赖：★ 纯 python3 标准库；★ 不调 docker（★ 行为判据用的是**自带的桩** ★）、
★ 不跑 go build、不起容器。
"""
from __future__ import annotations

import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = Path(os.environ.get(
    "LOCAL_V4_DEPLOY_SCRIPT",
    str(ROOT / "scripts" / "local-v4-build.sh")))
COMPOSE = Path(os.environ.get(
    "LOCAL_V4_DEPLOY_COMPOSE",
    str(ROOT / "docker-compose.v4-local.yml")))
PREFLIGHT = Path(os.environ.get(
    "LOCAL_V4_PREFLIGHT_SCRIPT",
    str(ROOT / "scripts" / "local-v4-preflight.sh")))

# ★ compose 的四个 bind 源目录（★ 契约要求两边一致 ★）
EXPECTED_DIRS = ("attachments", "raw-logs", "logs", "backups")

# ══════════════════════════════════════════════════════════════════════
# ★ L381 轮：★ 部署前可达性预检的契约常量 ★
# ══════════════════════════════════════════════════════════════════════

# ★ 预检必须覆盖的四条前提（★ 契约：★ 每个元组＝（★ 标签, ★ 必现的代码 token ★）★★
# ★ 口径：**只认非注释行**（★ 注释里写不算 ★）⇒ ★ 否则「在注释里提一句」就能骗过门 ★
PREREQ_TOKEN_RULES = (
    ("外部网络 acc-local-net", ("acc-local-net",)),
    ("外部网络 shared-infra", ("shared-infra",)),
    ("中心 PG 容器 llm-gateway-pg", ("llm-gateway-pg",)),
    ("会话存储 nbjl-redis", ("nbjl-redis",)),
)

# ★ 取证必须用**只读 docker 动作**（★ 否则「结论」就可能是复述文档 ★）
READONLY_DOCKER_CMDS = ("docker network ls", "docker inspect", "docker ps")

# ★ 阻塞项与降级项的函数名（★ 契约：★ 预检脚本用三行清单声明严重级 ★）
BLOCKING_FNS = ("check_external_networks", "check_pg_reachable", "check_bind_dirs")
DEGRADED_FNS = ("check_redis_optional",)

# ★ 假 docker（★ 桩 ★）：★ 只回放预设读数、★ 并把每次调用**记进日志** ★
# ★ ⇒ ★ 门既能断言「它读了哪些东西」、★ 也能断言「它**没做**改变宿主状态的事」 ★
_STUB_DOCKER = r"""#!/usr/bin/env bash
printf '%s\n' "$*" >> "${FAKE_DOCKER_LOG:-/dev/null}"
case "${1:-}" in
  info)
    exit 0
    ;;
  network)
    if [ "${2:-}" = "ls" ]; then
      printf '%s' "$FAKE_NETWORKS"
    fi
    exit 0
    ;;
  ps)
    case "$*" in
      *llm-gateway-pg*) printf '%s' "$FAKE_PG_STATE" ;;
      *nbjl-redis*) printf '%s' "$FAKE_REDIS_STATE" ;;
    esac
    exit 0
    ;;
  inspect)
    case "$*" in
      *NetworkSettings.Ports*) printf '%s' "$FAKE_PG_PORTS" ;;
      *) printf '%s' "$FAKE_PG_NETS" ;;
    esac
    exit 0
    ;;
esac
exit 0
"""

# ★ 行为判据用的四种场景（★ 全部是**预设读数**、★ 不是真 docker ★）
_SC_ALL_OK = {
    "networks": "acc-local-net\nshared-infra\n",
    "pg_state": "llm-gateway-pg running\n",
    "pg_nets": "shared-infra ",
    "pg_ports": '{"5432/tcp":null}',
    "redis_state": "nbjl-redis running\n",
}
_SC_NO_REDIS = dict(_SC_ALL_OK, redis_state="")
_SC_NO_ACC_NET = dict(_SC_ALL_OK, networks="shared-infra\n")
_SC_PG_OTHER_NET = dict(_SC_ALL_OK, pg_nets="bridge ")

FAILURES: list[str] = []
PASSED = 0
# ★ 负控重跑时用来抑制 ok 的打印与计数（★ 否则负控内部的「绿」会污染读数 ★）
_SUPPRESS = 0


class suppressed:
    """★ 负控重跑期间抑制 ok 的打印与计数（★ 失败仍照记、★ 负控要靠它 ★）。"""

    def __enter__(self) -> "suppressed":
        global _SUPPRESS
        _SUPPRESS += 1
        return self

    def __exit__(self, *exc: object) -> bool:
        global _SUPPRESS
        _SUPPRESS -= 1
        return False


def fail(msg: str) -> None:
    FAILURES.append(msg)


def ok(msg: str) -> None:
    global PASSED
    if _SUPPRESS:
        return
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


# ══════════════════════════════════════════════════════════════════════
# ★ L381 轮：★ 预检相关的工具函数 ★
# ══════════════════════════════════════════════════════════════════════


def code_lines(text: str) -> str:
    """★ 剥掉整行注释（★ 口径与其它门同源：★ 注释里写不算 ★）。"""
    return "\n".join(l for l in text.split("\n")
                     if not l.strip().startswith("#"))


def extract_name_list(text: str, name: str) -> list[str] | None:
    """★ 取形如 `NAME="a b c"` 的清单行（★ 契约 ★）。"""
    m = re.search(r'^[ \t]*' + re.escape(name) + r'[ \t]*=[ \t]*"([^"]*)"',
                  text, re.M)
    return m.group(1).split() if m else None


def func_span(text: str, name: str) -> tuple[int, int] | None:
    """★ 取函数的起止偏移（★ 按花括号配平 ★）。"""
    m = re.search(r'^[ \t]*' + re.escape(name) + r'[ \t]*\(\)[ \t]*\{',
                  text, re.M)
    if not m:
        return None
    start = text.index("{", m.end() - 1)
    depth = 0
    for j in range(start, len(text)):
        if text[j] == "{":
            depth += 1
        elif text[j] == "}":
            depth -= 1
            if depth == 0:
                return (m.start(), j + 1)
    return None


def func_body(text: str, name: str) -> str | None:
    """★ 取函数体（★ 含首尾花括号 ★）。"""
    span = func_span(text, name)
    return None if span is None else text[span[0]:span[1]]


def remove_func(text: str, name: str) -> str:
    """★ 删掉一个函数（★ 负控用 ★）。"""
    span = func_span(text, name)
    if span is None:
        return text
    return text[:span[0]] + text[span[1]:]


def make_home(with_dirs: bool, mode: int = 0o777) -> str:
    """★ 造一个假 HOME（★ 里面按需放好/不放那四个 bind 目录 ★）。"""
    home = tempfile.mkdtemp(prefix="v4preflight-home.")
    root = os.path.join(home, "Downloads", "kaixuan", "llm-gateway")
    os.makedirs(root, exist_ok=True)
    if with_dirs:
        for d in EXPECTED_DIRS:
            p = os.path.join(root, d)
            os.makedirs(p, exist_ok=True)
            os.chmod(p, mode)
    return home


def run_preflight(preflight_text: str, scenario: dict,
                  home: str) -> tuple[int, str, str]:
    """★ 用假 docker 真跑一遍预检 ⇒ 返回（★ 退出码, ★ 输出, ★ docker 调用日志 ★）。"""
    work = tempfile.mkdtemp(prefix="v4preflight.")
    try:
        bindir = os.path.join(work, "bin")
        os.makedirs(bindir)
        stub = os.path.join(bindir, "docker")
        with open(stub, "w", encoding="utf-8") as fh:
            fh.write(_STUB_DOCKER)
        os.chmod(stub, 0o755)
        log_path = os.path.join(work, "docker.log")
        script_path = os.path.join(work, "local-v4-preflight.sh")
        with open(script_path, "w", encoding="utf-8") as fh:
            fh.write(preflight_text)
        env = dict(os.environ)
        env["PATH"] = bindir + os.pathsep + env.get("PATH", "")
        env["FAKE_DOCKER_LOG"] = log_path
        env["FAKE_NETWORKS"] = scenario.get("networks", "")
        env["FAKE_PG_STATE"] = scenario.get("pg_state", "")
        env["FAKE_PG_NETS"] = scenario.get("pg_nets", "")
        env["FAKE_PG_PORTS"] = scenario.get("pg_ports", "")
        env["FAKE_REDIS_STATE"] = scenario.get("redis_state", "")
        env["HOME"] = home
        proc = subprocess.run(
            ["bash", script_path], env=env,
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            text=True, timeout=60)
        log = ""
        if os.path.exists(log_path):
            with open(log_path, encoding="utf-8") as fh:
                log = fh.read()
        return proc.returncode, proc.stdout, log
    finally:
        shutil.rmtree(work, ignore_errors=True)


def flipped(before: int, expect_kw: str, label: str) -> None:
    """★ 负控：★ 改坏后对应判据必须翻红（★ 且红在**那一条**上 ★）。"""
    new_msgs = FAILURES[before:]
    if not new_msgs:
        fail("★ 负控%s：★ 改坏后判据仍绿（★ 门没牙 ★）★" % label)
        return
    if not any(expect_kw in m for m in new_msgs):
        fail("★ 负控%s：★ 翻红了、★ 但红在别的判据上（★ %s ★）★"
             % (label, "；".join(new_msgs)))
        return
    del FAILURES[before:]
    ok("C8%s：★ 改坏 ⇒ 对应判据翻红 ★" % label)


# ══════════════════════════════════════════════════════════════════════
# ★ C6：★ 预检脚本存在、★ 且在 compose up 之前被**真正调用** ★
# ══════════════════════════════════════════════════════════════════════
def case_preflight_wired(script_text: str) -> None:
    if not PREFLIGHT.exists():
        fail("★ 预检脚本不存在：★ %s ★" % PREFLIGHT)
        return
    ok("C6：★ 预检脚本存在（★ %s ★）★" % PREFLIGHT.name)
    preflight_text = PREFLIGHT.read_text(encoding="utf-8")
    first = preflight_text.split("\n", 1)[0]
    if not first.startswith("#!") or "bash" not in first:
        fail("★ 预检脚本的 shebang 不是 bash（★ 逐字：%s ★）★" % first)
    else:
        ok("C6：★ 预检脚本是 bash 脚本（★ %s ★）★" % first)
    if "set -euo pipefail" not in preflight_text:
        fail("★ 预检脚本没有 set -euo pipefail ★")
    else:
        ok("C6：★ 预检脚本 set -euo pipefail ★")
    if not os.access(PREFLIGHT, os.X_OK):
        fail("★ 预检脚本**不可执行**（★ chmod +x ★）")
    else:
        ok("C6：★ 预检脚本可执行 ★")

    up = script_compose_up_index(script_text)
    if up < 0:
        fail("★ 脚本里找不到 compose 的 up 调用 ★")
        return
    lines = script_text.split("\n")
    # ★ 「真正调用」＝ ★ 同一行里既有 bash/sh、★ 又有预检脚本的路径 ★
    #   ★ 或指向那个路径的变量 ★
    # ★ ★★ 口径必须精确（★ 本轮实测踩到的坑 ★）★★：★
    # ★ 早先用 `\b(bash|sh)\b` 判「有没有调用」⇒ ★ 而路径里的 **.sh** 里那个 "sh"
    # ★ **恰好也匹配** ⇒ ★ 「把预检挪到 compose up 之后」那个负控**居然是绿的** ★
    # ★ ⇒ ⇒ 正解：★ 要求 bash/sh 后面**紧跟空白**、★ 且那个参数里出现路径 ★
    assign_vars = set()
    for l in lines:
        if l.lstrip().startswith("#"):
            continue
        m = re.search(
            r'^[ \t]*([A-Za-z_][A-Za-z0-9_]*)=[^#\n]*local-v4-preflight\.sh', l)
        if m:
            assign_vars.add(m.group(1))
    call_at = []
    for i, l in enumerate(lines):
        if l.lstrip().startswith("#"):
            continue
        m = re.search(r'\b(?:bash|sh)\b[ \t]+([^#\n]*)', l)
        if not m:
            continue
        arg = m.group(1)
        if "local-v4-preflight.sh" in arg:
            call_at.append(i)
            continue
        for v in assign_vars:
            if re.search(r'\$\{?' + re.escape(v) + r'\}?', arg):
                call_at.append(i)
                break
    if not call_at:
        fail("★ scripts/local-v4-build.sh **没有真正调用**预检脚本"
             "（★ 只在赋值/注释里提到不算 ★）★")
        return
    if min(call_at) > up:
        fail("★ 预检调用排在 compose up **之后**（★ 顺序反了 ⇒ ★ 预检形同虚设 ★）★")
        return
    ok("C6：★ build 脚本在 compose up **之前**调用了预检脚本 ★")
    # ★ 预检红了必须**中止**（★ 不能只是打个招呼就继续部署 ★）
    if not re.search(r'exit\s+"?\$\{?__preflight_rc', code_lines(script_text)):
        fail("★ build 脚本没有按预检的退出码退出（★ ⇒ 预检红了也会照常部署 ★）★")
    else:
        ok("C6：★ build 脚本按预检退出码中止（★ 预检红 ⇒ 不进入部署 ★）★")


# ══════════════════════════════════════════════════════════════════════
# ★ C7（★ 静态部分 ★）：★ 四条前提逐条可识别 ＋ 阻塞/降级分开 ★
# ══════════════════════════════════════════════════════════════════════
def case_preflight_static(preflight_text: str) -> None:
    code = code_lines(preflight_text)
    for label, toks in PREREQ_TOKEN_RULES:
        missing = [t for t in toks if t not in code]
        if missing:
            fail("★ 预检脚本里没有对【%s】的可识别检查（★ 缺：%s ★）★"
                 % (label, "、".join(missing)))
        else:
            ok("C7：★ 预检脚本有【%s】的可识别检查 ★" % label)
    missing_cmds = [c for c in READONLY_DOCKER_CMDS if c not in code]
    if missing_cmds:
        fail("★ 预检脚本没有用只读 docker 动作取证（★ 缺：%s ★）"
             "⇒ ★ 结论可能是复述文档 ★" % "、".join(missing_cmds))
    else:
        ok("C7：★ 预检用只读 docker 动作（%s）取证 ★"
           % "、".join(READONLY_DOCKER_CMDS))
    missing_dirs = [d for d in EXPECTED_DIRS if d not in code]
    perm_ok = any(p in code for p in ("ls -ld", "stat -c", "stat -f", "-perm "))
    if missing_dirs:
        fail("★ 预检脚本里没有对四个 bind 目录的检查（★ 缺：%s ★）★"
             % "、".join(missing_dirs))
    elif not perm_ok:
        fail("★ 预检脚本没有读目录权限位的动作（★ 缺 ls -ld / stat / -perm ★）★")
    else:
        ok("C7：★ 预检对四个 bind 目录逐个查存在性与权限位 ★")

    blocking = extract_name_list(preflight_text, "CHECKS_BLOCKING")
    degraded = extract_name_list(preflight_text, "CHECKS_DEGRADED")
    order = extract_name_list(preflight_text, "CHECKS_ORDER")
    if blocking is None or degraded is None or order is None:
        fail("★ 预检脚本没有用 CHECKS_BLOCKING / CHECKS_DEGRADED / CHECKS_ORDER"
             " 三行清单声明判据的严重级 ★")
        return
    miss_b = [f for f in BLOCKING_FNS if f not in blocking]
    if miss_b:
        fail("★ 阻塞清单里少了 %s（★ 阻塞项不得被当成降级 ★）★" % "、".join(miss_b))
    else:
        ok("C7：★ 阻塞清单 ＝ %s ★" % "、".join(BLOCKING_FNS))
    miss_d = [f for f in DEGRADED_FNS if f not in degraded]
    extra_d = [f for f in degraded if f not in DEGRADED_FNS]
    if miss_d or extra_d:
        fail("★ 降级清单 ＝ %s、★ 期望 ＝ %s（★ 降级项只能有 nbjl-redis 那一条 ★）★"
             % (degraded, list(DEGRADED_FNS)))
    else:
        ok("C7：★ 降级清单 ＝ %s（★ 只有 nbjl-redis 那一条 ★）★"
           % "、".join(DEGRADED_FNS))
    leaked = [f for f in DEGRADED_FNS if f in blocking]
    if leaked:
        fail("★ 降级项 %s 出现在阻塞清单里 ⇒ ★ **降级项不得导致非零退出** ★"
             % "、".join(leaked))
    else:
        ok("C7：★ 降级项没有混进阻塞清单 ★")
    if sorted(order) != sorted(list(blocking) + list(degraded)):
        fail("★ CHECKS_ORDER ＝ %s、★ 与阻塞＋降级两份清单之和不一致"
             "（★ 四条判据会漏跑或多跑 ★）★" % order)
    else:
        ok("C7：★ CHECKS_ORDER 覆盖了全部四条判据 ★")

    for f in BLOCKING_FNS:
        b = func_body(preflight_text, f)
        if b is None:
            fail("★ 预检脚本里找不到阻塞判据的函数 %s ★" % f)
        elif "block " not in b:
            fail("★ 阻塞判据 %s 的函数体里没有调 block（★ ⇒ 阻塞项不会导致非零退出 ★）★"
                 % f)
        else:
            ok("C7：★ 阻塞判据 %s 走 block（★ 影响退出码 ★）★" % f)
    for f in DEGRADED_FNS:
        b = func_body(preflight_text, f)
        if b is None:
            fail("★ 预检脚本里找不到降级判据的函数 %s ★" % f)
        elif "block " in b:
            fail("★ 降级判据 %s 的函数体里调了 block（★ ⇒ 降级项会导致非零退出 ★）★"
                 % f)
        elif "warn " not in b:
            fail("★ 降级判据 %s 的函数体里没有调 warn（★ ⇒ 降级没被讲清楚 ★）★" % f)
        else:
            ok("C7：★ 降级判据 %s 走 warn（★ 不影响退出码 ★）★" % f)


# ══════════════════════════════════════════════════════════════════════
# ★ C7（★ 行为部分 ★）：★ 用假 docker 把预检真跑一遍 ★
# ══════════════════════════════════════════════════════════════════════
def case_preflight_behavior(preflight_text: str) -> None:
    if shutil.which("bash") is None:
        fail("★ 本机没有 bash ⇒ ★ 预检的**行为**判据跑不了（★ 不是「通过」★）★")
        return
    home_ok = make_home(True, 0o777)
    home_missing = make_home(False)
    home_ro = make_home(True, 0o755)
    try:
        # ① 前提全齐 ⇒ 退出码 0、★ 四条诊断逐条出现
        rc, out, log = run_preflight(preflight_text, _SC_ALL_OK, home_ok)
        if rc != 0:
            fail("★ 预检在【前提全齐】的场景下退出码是 %s、★ 期望 0 ★\n%s" % (rc, out))
        else:
            missing = [n for n in ("[1/4]", "[2/4]", "[3/4]", "[4/4]") if n not in out]
            if missing:
                fail("★ 预检输出里没有 %s（★ 四条前提必须逐条诊断 ★）★"
                     % "、".join(missing))
            else:
                ok("C7：★ 前提全齐 ⇒ 退出码 0、★ 四条诊断逐条出现 ★")
        # ② 只读：★ docker 调用里不许有改变宿主状态的动作、★ 也不许建目录
        mutating = [ln for ln in log.split("\n")
                    if re.search(r'\b(network\s+create|compose|run|start|stop|rm)\b', ln)]
        if mutating:
            fail("★ 预检调了会改变宿主状态的 docker 命令：★ %s ★" % "；".join(mutating))
        else:
            ok("C7：★ 预检只调了只读 docker 动作（★ 无 network create / compose / run ★）★")
        created = os.path.join(home_missing, "Downloads", "kaixuan", "llm-gateway")
        if os.path.isdir(created) and any(
                os.path.isdir(os.path.join(created, d)) for d in EXPECTED_DIRS):
            fail("★ 预检**建了目录**（★ ⇒ 它不是只读的 ★）★")
        else:
            ok("C7：★ 预检**没有建目录**（★ 只读 ★）★")
        # ③ 缺 acc-local-net ⇒ 阻塞 ⇒ 非零退出
        rc, out, _ = run_preflight(preflight_text, _SC_NO_ACC_NET, home_ok)
        if rc == 0:
            fail("★ 缺 acc-local-net（★ 阻塞项 ★）时预检仍退出 0 ⇒ ★ 阻塞判据没牙 ★")
        elif "阻塞" not in out:
            fail("★ 缺 acc-local-net 时预检输出里没有「阻塞」字样 ★")
        else:
            ok("C7：★ 缺 acc-local-net ⇒ 判阻塞、★ 非零退出 ★")
        # ④ pg 与网关不同网 ⇒ 阻塞 ⇒ 非零退出
        rc, out, _ = run_preflight(preflight_text, _SC_PG_OTHER_NET, home_ok)
        if rc == 0:
            fail("★ pg 与网关不同网（★ 阻塞项 ★）时预检仍退出 0 ⇒ ★ 阻塞判据没牙 ★")
        else:
            ok("C7：★ pg 与网关不同网 ⇒ 判阻塞、★ 非零退出 ★")
        # ⑤ bind 目录不存在 ⇒ 阻塞 ⇒ 非零退出
        rc, out, _ = run_preflight(preflight_text, _SC_ALL_OK, home_missing)
        if rc == 0:
            fail("★ bind 目录不存在（★ 阻塞项 ★）时预检仍退出 0 ⇒ ★ 阻塞判据没牙 ★")
        else:
            ok("C7：★ bind 目录不存在 ⇒ 判阻塞、★ 非零退出 ★")
        # ⑥ bind 目录存在但对容器那个非 root 用户不可写 ⇒ 仍是阻塞
        rc, out, _ = run_preflight(preflight_text, _SC_ALL_OK, home_ro)
        if rc == 0:
            fail("★ bind 目录不可写（★ 阻塞项 ★）时预检仍退出 0 ⇒ ★ 阻塞判据没牙 ★")
        else:
            ok("C7：★ bind 目录不可写 ⇒ 判阻塞、★ 非零退出 ★")
    finally:
        for h in (home_ok, home_missing, home_ro):
            shutil.rmtree(h, ignore_errors=True)
    # ⑦ 降级项**不得**导致非零退出
    case_preflight_degraded_not_blocking(preflight_text)


def case_preflight_degraded_not_blocking(preflight_text: str) -> None:
    """★ 【降级-不阻塞判据】：★ 缺 nbjl-redis ⇒ 只降级、★ 退出码仍为 0 ★。"""
    if shutil.which("bash") is None:
        fail("★ 本机没有 bash ⇒ ★ 降级判据跑不了 ★")
        return
    home = make_home(True, 0o777)
    try:
        rc, out, _ = run_preflight(preflight_text, _SC_NO_REDIS, home)
    finally:
        shutil.rmtree(home, ignore_errors=True)
    if rc != 0:
        fail("★【降级-不阻塞判据】★ 缺 nbjl-redis 时预检退出码是 %s、★ 期望 0"
             "（★ 降级项**不得**导致非零退出 ★）★" % rc)
        return
    if "降级" not in out:
        fail("★【降级-不阻塞判据】★ 缺 nbjl-redis 时输出里没有「降级」字样"
             "⇒ ★ 没把降级讲清楚 ★")
        return
    ok("C7：★ 缺 nbjl-redis ⇒ 只降级、★ 退出码仍为 0 ★")


# ══════════════════════════════════════════════════════════════════════
# ★ C8：★ 负控 —— ★ 改坏预检 ⇒ 对应判据必须翻红 ★
# ══════════════════════════════════════════════════════════════════════
def case_preflight_negative_control(preflight_text: str) -> None:
    # ① 去掉降级项的检查（★ 整段函数 ＋ 清单条目 ★）⇒ C7 必须红
    before = len(FAILURES)
    mutated = remove_func(preflight_text, DEGRADED_FNS[0])
    mutated = mutated.replace(DEGRADED_FNS[0], "check_removed_by_negative_control")
    with suppressed():
        case_preflight_static(mutated)
    flipped(before, "nbjl-redis", "①")

    # ② 把降级项改成阻塞 ⇒ 「降级不得非零退出」必须红
    before = len(FAILURES)
    mutated2 = preflight_text.replace(
        'warn "nbjl-redis（会话存储）"', 'block "nbjl-redis（会话存储）"')
    if mutated2 == preflight_text:
        fail("★ 负控②：★ 没能在预检脚本里找到降级项的 warn 调用 ★")
    else:
        with suppressed():
            case_preflight_degraded_not_blocking(mutated2)
        flipped(before, "降级-不阻塞判据", "②")

    # ③ 把阻塞项（★ acc-local-net 那条 ★）从清单里拿掉 ⇒ C7 的静态判据必须红
    before = len(FAILURES)
    mutated3 = preflight_text.replace(
        "CHECKS_BLOCKING=\"check_external_networks check_pg_reachable check_bind_dirs\"",
        "CHECKS_BLOCKING=\"check_pg_reachable check_bind_dirs\"")
    if mutated3 == preflight_text:
        fail("★ 负控③：★ 没能在预检脚本里找到 CHECKS_BLOCKING 清单行 ★")
    else:
        with suppressed():
            case_preflight_static(mutated3)
        flipped(before, "阻塞清单里少了", "③")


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

    # ── L381 轮：★ 部署前可达性预检 ★
    preflight_text = ""
    if PREFLIGHT.exists():
        try:
            preflight_text = PREFLIGHT.read_text(encoding="utf-8")
        except OSError as e:
            print(f"★ 读预检脚本失败：★ {e} ★", file=sys.stderr)
    case_preflight_wired(script_text)
    if preflight_text:
        case_preflight_static(preflight_text)
        case_preflight_behavior(preflight_text)
        case_preflight_negative_control(preflight_text)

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

#!/usr/bin/env python3
"""★ 本地 arm64 镜像构建路径的**生成者↔消费者**契约门（★ 2026-12-05 L357 轮 ★）。

★ 为什么要有这道门：★
★ L355 轮把「构建卡死」定位到真根因（★ 10GB 构建上下文 ★），★ L356 轮顺带查清了
★ `.build-local/llm-gateway-go` 的**生成者**（★ `scripts/local-v4-build.sh` 自己 go build ★）
★ 与**消费者**（★ `Dockerfile.local-arm64` 的 COPY 源 ★）★
★ ⇒ ★ 但「谁生成它」答完不等于「这条路径本身可用」★ ⇒ ★ L357 轮实测第 1、2 步 ★
★ ⇒ ★ 而「生成者与消费者对得上」这件事**没有任何门守着** ★
★   （★ 改脚本的 `-o` 目标而不改 Dockerfile 的 COPY 源 ⇒ ★ 镜像构建会**晚一步**才炸 ★）
★
★ 本门守住四件事：★
★   ① **生成者侧**：★ 脚本确实产出 `.build-local/llm-gateway-go`（★ 目标路径／源包／★
★      vendor 模式／linux-arm64／GOCACHE 隔离 ★）★
★   ② **消费者侧**：★ Dockerfile 确实 COPY 那个文件 ＋ `web/dist` ★
★   ③ **两者对得上**（★ 本门的核心 ★）：★ 生成者的输出路径 ＝ 消费者的 COPY 源 ★
★      且**编译步骤排在 docker build 之前**（★ 顺序反了 ⇒ COPY 时文件还不存在 ★）★
★   ④ **负控**：★ 改坏生成者／消费者／顺序 ⇒ 对应判据必须翻红（★ 证明门有牙 ★）★
★
★ 零外部依赖：★ 纯 python3 标准库；★ 不调 docker、不跑 go build。
"""
from __future__ import annotations

import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = Path(os.environ.get(
    "MOCK_ONLY_LOCAL_ARM64_SCRIPT",
    str(ROOT / "scripts" / "local-v4-build.sh")))
DOCKERFILE = Path(os.environ.get(
    "MOCK_ONLY_LOCAL_ARM64_DOCKERFILE",
    str(ROOT / "Dockerfile.local-arm64")))

# ★ 负控的子进程必须**不再**跑负控 ⇒ ★ 否则无限递归 ★
IN_NEGATIVE_CONTROL = os.environ.get("MOCK_ONLY_GUARD_NEGATIVE") == "1"

FAILURES: list[str] = []
PASSED = 0
SKIPPED = 0


def check(name: str, condition: bool, detail: str = "") -> None:
    global PASSED
    if condition:
        PASSED += 1
        print(f"  ✓ {name}")
    else:
        FAILURES.append(f"{name}：{detail}")
        print(f"  ✗ {name} —— {detail}")


def skip(name: str, why: str) -> None:
    global SKIPPED
    SKIPPED += 1
    print(f"  ○ {name} —— SKIP：{why}")


def logical_lines(path: Path) -> list[tuple[int, str]]:
    """★ 返回 (行号, 去掉注释与续行后的逻辑行) ★。"""
    if not path.exists():
        return []
    raw = path.read_text(encoding="utf-8").splitlines()
    out: list[tuple[int, str]] = []
    buf = ""
    start = 0
    for i, line in enumerate(raw, 1):
        stripped = line.strip()
        if not buf:
            if not stripped or stripped.startswith("#"):
                continue
            start = i
            buf = stripped
        else:
            buf += " " + stripped
        if buf.endswith("\\"):
            buf = buf[:-1].rstrip()
            continue
        out.append((start, buf))
        buf = ""
    if buf:
        out.append((start, buf))
    return out


def parse_script(path: Path) -> dict:
    """★ 从脚本里抽出「生成者」的关键事实 ★。"""
    facts = {
        "exists": path.exists(),
        "out": None,          # ★ go build 的 -o 目标 ★
        "pkg": None,          # ★ go build 的源包 ★
        "vendor": False,
        "goos": None,
        "goarch": None,
        "mkdir": False,
        "gocache": False,
        "build_line": None,   # ★ go build 所在行 ★
        "docker_line": None,  # ★ docker build 所在行 ★
        "guard": False,       # ★ web/dist 缺失时 exit 的守卫 ★
    }
    for lineno, text in logical_lines(path):
        if "go build" in text:
            facts["build_line"] = lineno
            m = re.search(r"-o\s+(\S+)", text)
            if m:
                facts["out"] = m.group(1)
            m = re.search(r"(-mod=vendor)", text)
            if m:
                facts["vendor"] = True
            m = re.search(r"GOOS=(\S+)", text)
            if m:
                facts["goos"] = m.group(1)
            m = re.search(r"GOARCH=(\S+)", text)
            if m:
                facts["goarch"] = m.group(1)
            # ★ 源包＝-o 之后的最后一个参数 ★
            tail = text.split()
            if len(tail) >= 2 and tail[-2].startswith("-") is False:
                facts["pkg"] = tail[-1]
        if "mkdir -p .build-local" in text:
            facts["mkdir"] = True
        if "gocache_use" in text:
            facts["gocache"] = True
        if re.search(r"docker build\b", text):
            facts["docker_line"] = lineno
    # ★ web/dist 守卫是**多行块**（★ `if [ ! -f web/dist/index.html ]; then` / ★ `echo` / ★ `exit 1` / ★ `fi` ★）
    #   ⇒ ★ 逐逻辑行匹配必然漏 ⇒ ★ 改成「命中行之后的若干行内有没有 exit 1」★
    if path.exists():
        raw = path.read_text(encoding="utf-8").splitlines()
        for i, line in enumerate(raw):
            if "web/dist/index.html" in line and not line.strip().startswith("#"):
                window = "\n".join(raw[i:i + 6])
                if re.search(r"\bexit 1\b", window):
                    facts["guard"] = True
                    break
    return facts


def parse_dockerfile(path: Path) -> dict:
    """★ 从 Dockerfile 里抽出「消费者」的关键事实 ★。"""
    facts = {"exists": path.exists(), "copies": [], "from": None,
             "workdir": None, "home": None, "runs": [], "user": None}
    for _lineno, text in logical_lines(path):
        if text.startswith("FROM "):
            facts["from"] = text.split()[1] if len(text.split()) > 1 else ""
        if text.startswith("COPY "):
            parts = text.split()
            if len(parts) >= 3:
                facts["copies"].append(parts[1])
        if text.startswith("WORKDIR "):
            facts["workdir"] = text.split(None, 1)[1].strip()
        if text.startswith("USER "):
            facts["user"] = text.split(None, 1)[1].strip()
        if text.startswith("ENV "):
            m = re.search(r"HOME=(\S+)", text)
            if m:
                facts["home"] = m.group(1)
        if text.startswith("RUN "):
            facts["runs"].append(text)
    return facts


def case_generator() -> None:
    print("\n[1] 生成者侧：★ 脚本确实产出 .build-local/llm-gateway-go ★")
    f = parse_script(SCRIPT)
    if not f["exists"]:
        check("A0 构建脚本存在", False, f"{SCRIPT} 不存在")
        return
    check("A0 构建脚本存在", True)
    check("A1 go build 有 -o 目标", f["out"] is not None,
          "脚本里找不到 `-o <路径>` ⇒ ★ 产物路径无从判定 ★")
    check("A2 go build 的源包是 ./cmd/gateway", f["pkg"] == "./cmd/gateway",
          f"实测源包 {f['pkg']!r} ⇒ ★ 产物不是网关主程序 ★")
    check("A3 build 前会 mkdir -p .build-local", f["mkdir"],
          "脚本没有 `mkdir -p .build-local` ⇒ ★ 产物目录可能不存在 ★")
    check("A4 用 -mod=vendor（★ 不拉网络依赖 ★）", f["vendor"],
          "脚本没用 -mod=vendor ⇒ ★ 构建会依赖网络 ★")
    check("A5 交叉编译目标是 linux/arm64",
          f["goos"] == "linux" and f["goarch"] == "arm64",
          f"实测 GOOS={f['goos']!r} GOARCH={f['goarch']!r} ⇒ ★ 与本地 arm64 镜像的运行平台不符 ★")
    check("A6 GOCACHE 被隔离到专用目录（★ gocache_use ★）", f["gocache"],
          "脚本没有 gocache_use ⇒ ★ 会往用户全局 Go 缓存里写 ★")


def case_consumer() -> None:
    print("\n[2] 消费者侧：★ Dockerfile 确实 COPY 那些输入 ★")
    d = parse_dockerfile(DOCKERFILE)
    if not d["exists"]:
        check("B0 Dockerfile.local-arm64 存在", False, f"{DOCKERFILE} 不存在")
        return
    check("B0 Dockerfile.local-arm64 存在", True)
    check("B1 FROM 基础镜像存在", bool(d["from"]), "Dockerfile 没有 FROM 行")
    check("B2 COPY 了 .build-local/llm-gateway-go",
          ".build-local/llm-gateway-go" in d["copies"],
          f"实测 COPY 源 {d['copies']} ⇒ ★ 镜像里没有网关二进制 ★")
    check("B3 COPY 了 web/dist", "web/dist" in d["copies"],
          f"实测 COPY 源 {d['copies']} ⇒ ★ 镜像里没有前端产物 ★")


def case_alignment() -> None:
    print("\n[3] 对应关系：★ 生成者的产物 ＝ 消费者的输入 ★（★ 本门的核心 ★）")
    f = parse_script(SCRIPT)
    d = parse_dockerfile(DOCKERFILE)
    if not (f["exists"] and d["exists"]):
        return
    check("C1 生成者的 -o 目标 ＝ Dockerfile 的 COPY 源",
          f["out"] is not None and f["out"] in d["copies"],
          f"脚本产出 {f['out']!r}、★ 而 Dockerfile COPY 源是 {d['copies']} "
          f"⇒ ★ 生成者与消费者对不上、★ 镜像构建会晚一步才炸 ★")
    check("C2 生成者的源包在仓内真实存在",
          bool(f["pkg"]) and (ROOT / f["pkg"].lstrip("./")).exists(),
          f"源包 {f['pkg']!r} 在仓内不存在 ⇒ ★ 脚本跑起来必然失败 ★")
    if f["build_line"] is not None and f["docker_line"] is not None:
        check("C3 编译步骤排在 docker build **之前**",
              f["build_line"] < f["docker_line"],
              f"go build 在第 {f['build_line']} 行、★ docker build 在第 {f['docker_line']} 行 "
              f"⇒ ★ 顺序反了 ⇒ COPY 时二进制还不存在 ★")
    else:
        skip("C3 编译步骤排在 docker build 之前", "脚本里没定位到两个步骤")
    check("C4 web/dist 缺失时有守卫（★ 脚本会 exit 1 ★）", f["guard"],
          "脚本没在 web/dist 缺失时退出 ⇒ ★ 会构建出一个没有前端的镜像 ★")


def _run_broken(name: str, script_text: str | None, docker_text: str | None,
                expect: str, why: str) -> None:
    """★ 在临时副本上改坏一处 ⇒ 对应判据必须翻红 ★。"""
    with tempfile.TemporaryDirectory() as td:
        env = dict(os.environ, MOCK_ONLY_GUARD_NEGATIVE="1")
        if script_text is not None:
            p = Path(td) / "local-v4-build.sh"
            p.write_text(script_text, encoding="utf-8")
            env["MOCK_ONLY_LOCAL_ARM64_SCRIPT"] = str(p)
        if docker_text is not None:
            p = Path(td) / "Dockerfile.local-arm64"
            p.write_text(docker_text, encoding="utf-8")
            env["MOCK_ONLY_LOCAL_ARM64_DOCKERFILE"] = str(p)
        proc = subprocess.run([sys.executable, str(Path(__file__).resolve())],
                              capture_output=True, text=True, env=env)
        check(name, expect in proc.stdout,
              f"改坏之后 {expect!r} 没有出现 ⇒ ★ 该判据没在真的被测 ★（{why}）")


def case_negative_control() -> None:
    print("\n[5] 负控：★ 证明门有牙 ★")
    if IN_NEGATIVE_CONTROL:
        print("  ○ D —— SKIP：★ 负控子进程里不再跑负控（★ 防无限递归 ★）")
        return
    if not (SCRIPT.exists() and DOCKERFILE.exists()):
        check("D0 负控有素材", False, "脚本或 Dockerfile 不存在")
        return
    src = SCRIPT.read_text(encoding="utf-8")
    dock = DOCKERFILE.read_text(encoding="utf-8")

    broken_script = src.replace("-o .build-local/llm-gateway-go",
                                "-o .build-local/gateway-other")
    check("D0 负控改坏生效（★ 生成者的 -o 目标被改 ★）",
          broken_script != src, "负控替换没生效")
    if broken_script != src:
        _run_broken("D1 改掉生成者的 -o 目标 ⇒ C1 必须翻红",
                    broken_script, None,
                    "✗ C1 生成者的 -o 目标",
                    "生成者与消费者的对应关系断了")

    broken_dock = dock.replace("COPY .build-local/llm-gateway-go",
                               "COPY .build-local/gateway-other")
    check("D2 负控改坏生效（★ 消费者的 COPY 源被改 ★）",
          broken_dock != dock, "负控替换没生效")
    if broken_dock != dock:
        _run_broken("D3 改掉消费者的 COPY 源 ⇒ C1 必须翻红",
                    None, broken_dock,
                    "✗ C1 生成者的 -o 目标",
                    "生成者与消费者的对应关系断了")

    # ★ 顺序负控：★ 把 docker build 挪到 go build 之前 ★
    lines = src.splitlines()
    bi = next((i for i, l in enumerate(lines) if "go build" in l), None)
    di = next((i for i, l in enumerate(lines)
               if re.search(r"docker build\b", l)), None)
    if bi is not None and di is not None and bi < di:
        reordered = lines[:bi] + [lines[di]] + lines[bi:di] + lines[di + 1:]
        broken_order = "\n".join(reordered) + "\n"
        _run_broken("D4 把 docker build 挪到编译之前 ⇒ C3 必须翻红",
                    broken_order, None,
                    "✗ C3 编译步骤排在 docker build",
                    "步骤顺序断了")

    # ★ 运行期负控：★ 把 WORKDIR 改回 `/` ⇒ E1 必须翻红 ★
    broken_wd = re.sub(r"(?m)^WORKDIR\s+\S+", "WORKDIR /", dock)
    check("D5 负控改坏生效（★ WORKDIR 被改回 `/` ★）",
          broken_wd != dock, "负控替换没生效")
    if broken_wd != dock:
        _run_broken("D6 把 WORKDIR 改回 `/` ⇒ E1 必须翻红",
                    None, broken_wd,
                    "✗ E1 有 WORKDIR",
                    "相对路径会落到 `/` 之下")

    # ★ 运行期负控：★ 去掉 ENV HOME ⇒ E4 必须翻红 ★
    broken_home = re.sub(r"(?m)^ENV HOME=.*\n", "", dock)
    check("D7 负控改坏生效（★ ENV HOME 被删 ★）",
          broken_home != dock, "负控替换没生效")
    if broken_home != dock:
        _run_broken("D8 删掉 ENV HOME ⇒ E4 必须翻红",
                    None, broken_home,
                    "✗ E4 HOME 有声明",
                    "HOME 不可写")


def case_runtime_writable() -> None:
    """★ E：★ 运行身份必须能写 WORKDIR 与 HOME（★ L359 轮实测出来的缺陷 ★）★"""
    print("\n[4] 运行时可写：★ WORKDIR 与 HOME 必须对运行身份可写 ★")
    d = parse_dockerfile(DOCKERFILE)
    if not d["exists"]:
        check("E0 Dockerfile 存在", False, f"{DOCKERFILE} 不存在")
        return
    check("E0 Dockerfile 存在", True)
    wd = d["workdir"]
    check("E1 有 WORKDIR 且**不是** `/`（★ 相对路径 ./logs、./data 落在 WORKDIR 下 ★）",
          bool(wd) and wd != "/",
          f"实测 WORKDIR={wd!r} ⇒ ★ 相对路径会落到 `/` 之下、★ 非 root 无权创建 ★")
    user = d["user"]
    check("E2 运行身份不是 root", bool(user) and user != "root",
          f"实测 USER={user!r} ⇒ ★ 换一个非 root 身份后目录归属没跟上就会起不来 ★")
    runs = " ".join(d["runs"])
    if wd:
        check("E3 WORKDIR 目录被 mkdir 且 chown 给运行身份",
              wd in runs and "chown" in runs and user in runs,
              f"实测 RUN 行里没有同时出现 {wd!r} 与 chown ⇒ ★ 目录归属没交给运行身份 ★")
    else:
        skip("E3 WORKDIR 目录被 mkdir 且 chown 给运行身份", "没有 WORKDIR")
    home = d["home"]
    check("E4 HOME 有声明且被创建（★ ops reporter 会 `mkdir $HOME` ★）",
          bool(home) and home in runs,
          f"实测 HOME={home!r} ⇒ ★ HOME 不可写 ⇒ ★ 启动期报错 ★")


def main() -> int:
    print("本地 arm64 镜像构建路径契约门（L358／L359 轮）")
    print(f"  script     : {SCRIPT}")
    print(f"  dockerfile : {DOCKERFILE}")
    case_generator()
    case_consumer()
    case_alignment()
    case_runtime_writable()
    case_negative_control()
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

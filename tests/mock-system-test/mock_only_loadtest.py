#!/usr/bin/env python3
"""mock-only gateway stress harness — production cmd/gateway + fake vendors.

Scope (deliberately honest):
  * The gateway under test IS the production cmd/gateway binary running in
    the lgw-mock-only compose stack. This is NOT the buffered test gateway
    from tests/stress/gateway — that one stays a unit-level harness.
  * Every upstream is a mock-vendor-* container. Real vendor names appear
    nowhere: models are mock-model-{fast,long,stream}, the data-plane key
    is the stack-local mock-only-gateway-key.
  * Fault injection goes through each mock's POST /admin/state; gateway-side
    cooldown/probe recovery goes through the gateway's own admin API
    (node-probe-state/reset + reset-availability + recover) — the same
    levers an operator has, nothing bypasses the product.

Usage (inside the `clients` container, or anywhere that can reach the net):
  python3 mock_only_loadtest.py                    # full suite
  python3 mock_only_loadtest.py --scenarios S01,S12,S13
  python3 mock_only_loadtest.py --quick            # reduced counts

Outputs: reports/mock-only-<ts>.json and .md; exit 0 only if all selected
scenarios pass.
"""

from __future__ import annotations

import argparse
import http.client
import json
import os
import re
import socket
import statistics
import uuid
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from collections import Counter
from datetime import datetime, timezone
from pathlib import Path

GATEWAY = os.environ.get("GATEWAY_URL", "http://gateway:8781")
API_KEY = os.environ.get("GATEWAY_API_KEY", "mock-only-gateway-key")
ADMIN_USER = os.environ.get("ADMIN_USER", "admin")
ADMIN_PASSWORD = os.environ.get("ADMIN_PASSWORD", "mock-only-admin-password")
MOCK_URLS = {
    "alpha": os.environ.get("MOCK_ALPHA_URL", "http://mock-alpha:18101"),
    "beta": os.environ.get("MOCK_BETA_URL", "http://mock-beta:18101"),
    "gamma": os.environ.get("MOCK_GAMMA_URL", "http://mock-gamma:18101"),
    "delta": os.environ.get("MOCK_DELTA_URL", "http://mock-delta:18101"),
}
VENDOR_IDS = {95001: "alpha", 95002: "beta", 95003: "gamma", 95004: "delta"}
MODELS = ["mock-model-fast", "mock-model-long", "mock-model-stream"]
REPORT_DIR = Path(os.environ.get("MOCK_REPORT_DIR", "reports"))

# ★★★ 量具侧端点清单（★ 单一真源、★ 契约门 `tests/mock_only_endpoint_contract_test.py` 读它 ★）★★★
# ★ 为什么要有这张表：★ 上一轮实测发现脚本调的
# ★ `POST /api/providers/{pid}/credentials/{cid}/recover` **在产品里不存在**
# ★ （★ 凭据级子路径只有 reset-availability／reset-quota／reset-fp-slots／release-fp-slot／
# ★ fp-slot-stats／default-probe-model／pick-default-probe-model ★）
# ★ ⇒ ★ 终版报告里那 4 条 404 就是它、★ **那条腿实为空操作** ★
# ★ ⇒ ★ 而【为什么没当场发现】★ ＝ **没人拿产品自己的路由表去对拍量具调了什么**
# ★ ⇒ ★ 本表把「量具调哪些端点」收到一处、★ 并由契约门逐条与产品路由对拍
# ★ ⇒ ★ ⇒ **同一类缺陷不能再悄悄溜进来** ★
# ★ 形态：★ name → (method, path-template) ★；★ 占位符 {pid}／{cid} 由调用处填 ★
ADMIN_ENDPOINTS: dict[str, tuple[str, str]] = {
    "auth_token": ("POST", "/api/auth/token"),
    "auth_change_password": ("PUT", "/api/auth/change-password"),
    "provider_credentials": ("GET", "/api/providers/{pid}/credentials"),
    "credential_reset_availability": ("POST", "/api/providers/{pid}/credentials/{cid}/reset-availability"),
    "provider_probe_state_reset": ("POST", "/api/providers/{pid}/node-probe-state/reset"),
    "provider_batch_recover": ("POST", "/api/providers/{pid}/batch-recover"),
    # ★ 2026-12-05（L353 轮）★：★ **恢复腿的主力端点** ★
    # ★ 为什么它是主力：★ `reset-availability` 与 `batch-recover` **只改 DB 侧状态**
    # ★ （★ availability_state／绑定可用性 ★）⇒ ★ 而**熔断器是进程内状态机**
    # ★ （★ 见 `internal/routeguard/routeguard.go` 包注释：★ 真实熔断由 dispatch 的
    # ★ credential.Manager.Allow 执行 ★）⇒ ★ **DB 端点根本关不掉它** ★
    # ★ ⇒ ★ 实测：★ admin 恢复后 alpha 的绑定已被判 routable（3/3）、★ 但 alpha 仍拿不到流量
    # ★ ⇒ ★ 而 force-recover 会走完整恢复链（★ 含 resetInMemoryNodeState ★）
    # ★   （★ `admin/provider_offer_force_recover.go:740` ★）
    "credential_force_recover": ("POST", "/api/providers/credentials/{cid}/force-recover"),
    # ★ 只读诊断：★ 按 unavailable_reason 给出绑定分组（★ 用来归因「为什么没接流」★）
    "provider_routable_summary": ("GET", "/api/providers/{pid}/routable-summary"),
}


def endpoint(name: str, **subs: int) -> tuple[str, str]:
    """取清单里的 (method, url)：★ 占位符按调用处给的 id 填 ★。

    ★ 调用点**只许经这里取端点** ★ ⇒ ★ 契约门才能保证
    ★ 「量具调了什么」与「产品有什么」逐条对得上 ★
    """
    method, template = ADMIN_ENDPOINTS[name]
    for key, value in subs.items():
        template = template.replace("{" + key + "}", str(value))
    return method, f"{GATEWAY}{template}"

VENDOR_RE = re.compile(r"\[mock-vendor-(\w+) reply\]")
ID_RE = re.compile(r"chatcmpl-mock-vendor-(\w+)-")

SCENARIOS: list[dict] = []
_print_lock = threading.Lock()


# ★ 2026-12-05（L353 轮）★：★ 迁移失败台账的**读取路径**修正 ★
# ★ 事实：★ 台账由 PG 容器内的 init 写在 `/tmp/mock-only-migration-failures.txt`
# ★ （★ `tests/mock-system-test/mock-only-init.sh` ★）⇒ ★ 而压测脚本跑在
# ★ **clients 容器**里、★ 读的是**自己进程的** `/tmp/...` ⇒ ★ 文件不在那儿
# ★ ⇒ ★ 报告恒 0、★ 而实测 22 条 ★
# ★ 修法：★ 改读**起栈脚本已经落盘的那份**（★ `reports/migration-failures.txt` ★
# ★ —— ★ clients 容器把 `./reports` 以 rw 挂到 `/workspace/reports` ★
# ★ ⇒ ★ 容器内外同一相对路径 ★）★ 且 ★ **「没读到」与「读到 0 条」必须分开记** ★
# ★ ★ 而【诚实边界】★★：★ 该文件由起栈脚本在**起栈阶段**写、★ 而 init 只在
# ★ **全新卷**上跑一次 ⇒ ★ ⇒ **第二次起栈（沿用旧卷）时它不存在或为空** ⇒
# ★ ⇒ 报告里必须写「未采集」而不是「0 条」 ★★★
MIGRATION_LEDGER_FILE = Path(__file__).resolve().parent / "reports" / "migration-failures.txt"

# ★ 2026-12-05（L353 轮）★：★ 台账**来源元数据**的伴生文件 ★
# ★ 为什么要有它：★ 台账正文只说「有哪几条失败」、★ 不说「这���条是哪一代采到的」★
# ★ ⇒ ★ 落盘副本在 PG 容器被重建后**依然存在**（★ init 不再跑、★ 文件没被清 ★）
# ★ ⇒ ★ 只看正文**分不出**「本轮 init 采的」与「上一轮留下的」★
# ★ ⇒ ★ 起栈脚本写一份 meta（★ 来源／采集时刻／卷标识 ★）⇒ ★ 报告据此说清 ★
MIGRATION_LEDGER_META_FILE = Path(__file__).resolve().parent / "reports" / "migration-failures.meta"

# ★ 三态口径的中文说明（★ 与 `tests/mock-system-test/migration-ledger.sh` 同源 ★）
LEDGER_SOURCE_LABELS = {
    "pg-init": "本轮 init 采集（★ 权威 ★）",
    "host-copy": "沿用落盘副本（★ PG 容器已重建、★ 本轮 init 未重跑 ★）",
    "not-collected": "**未采集**（★ 读不到台账、★ 这不是「0 条」 ★）",
    "legacy": "落盘副本但**无 meta**（★ 来源未知 ★）",
}


def read_migration_ledger() -> dict:
    """读迁移失败台账（★ 三态口径：★ 采集到 N 条 / 采集到 0 条 / 未采集 ★）。

    ★ 与起栈脚本 `tests/mock-system-test/migration-ledger.sh` **同一口径** ★
    ★ —— ★ 那份负责**判定有没有采集到**、★ 这份负责**读出来并带上来源** ★
    ★ ⇒ ★ 两边不会再各说各话 ★
    """
    info = {
        "path": str(MIGRATION_LEDGER_FILE),
        "present": False,
        "count": None,
        "source": "not-collected",
        "collected_at": None,
        "volume_id": None,
        "mtime": None,
    }
    meta: dict = {}
    if MIGRATION_LEDGER_META_FILE.exists():
        try:
            meta = json.loads(MIGRATION_LEDGER_META_FILE.read_text(encoding="utf-8"))
        except Exception:  # noqa: BLE001
            meta = {}
    info["collected_at"] = meta.get("collected_at")
    info["volume_id"] = meta.get("volume_id")
    if not MIGRATION_LEDGER_FILE.exists():
        # ★ 正文不在 ⇒ ★ 以正文为准 ⇒ ★ **未采集**（★ 不是 0 条 ★）★
        return info
    text = MIGRATION_LEDGER_FILE.read_text(errors="replace")
    info["present"] = True
    info["count"] = len([l for l in text.splitlines() if l.startswith("=== ")])
    info["source"] = meta.get("source") or "legacy"
    info["mtime"] = datetime.fromtimestamp(
        MIGRATION_LEDGER_FILE.stat().st_mtime, timezone.utc).isoformat()
    return info


def migration_ledger_env() -> tuple[dict, str]:
    """读台账并组装成 env_info 片段（★ 报告与日志**共用这一条路** ★）。

    ★ ★★ 【★ 为什么抽出来 ★】★★：★ 契约门 `tests/mock_only_migration_ledger_contract_test.py`
    ★ 要验「报告里写出来的来源口径」⇒ ★ 若门自己拼一份 env_info 去喂 write_report ⇒ ★
    ★ **测的就不是产品真正走的那条路** ⇒ ★ ⇒ ★ 门与运行**共用本函数** ★
    """
    info = read_migration_ledger()
    ledger = ""
    if info["present"]:
        ledger = MIGRATION_LEDGER_FILE.read_text(errors="replace")
    env = {
        "migration_ledger_source": info["path"],
        "migration_ledger_present": info["present"],
        "migration_ledger_mtime": info["mtime"],
        "migration_ledger_origin": info["source"],
        "migration_ledger_origin_label": LEDGER_SOURCE_LABELS.get(
            info["source"], info["source"]),
        "migration_ledger_collected_at": info["collected_at"],
        "migration_ledger_volume_id": info["volume_id"],
        # ★ 「未采集」与「采集到 0 条」必须分开 ★ ⇒ ★ 否则报告读者无从分辨 ★
        "migration_failures": info["count"],
    }
    return env, ledger


def log(msg: str) -> None:
    with _print_lock:
        print(f"[{datetime.now().strftime('%H:%M:%S')}] {msg}", flush=True)


# ══════════════════════════════════════════════════════════════════════
# HTTP plumbing (stdlib; one keep-alive connection per worker thread)
# ══════════════════════════════════════════════════════════════════════

_thread_local = threading.local()


def _conn() -> http.client.HTTPConnection:
    conn = getattr(_thread_local, "conn", None)
    if conn is None:
        parsed = urllib.parse.urlparse(GATEWAY)
        conn = http.client.HTTPConnection(parsed.hostname, parsed.port, timeout=60)
        _thread_local.conn = conn
    return conn


def _reset_conn() -> None:
    conn = getattr(_thread_local, "conn", None)
    if conn is not None:
        try:
            conn.close()
        except Exception:
            pass
    _thread_local.conn = None


def percentile(values: list[float], p: float) -> float:
    if not values:
        return 0.0
    vals = sorted(values)
    idx = max(0, min(len(vals) - 1, int(p / 100.0 * (len(vals) - 1) + 0.5)))
    return vals[idx]


def classify_error(status: int, err: str | None) -> str:
    if err:
        low = err.lower()
        if "timeout" in low:
            return "timeout"
        if any(k in low for k in ("refused", "reset", "broken pipe", "connection")):
            return "connection_error"
        return "client_exception"
    if 200 <= status < 300:
        return "-"
    if status == 429:
        return "rate_limited_429"
    if status >= 500:
        return "server_error_5xx"
    if status == 413:
        return "payload_too_large"
    return f"http_{status}"


def chat_once(*, model: str, messages: list[dict], stream: bool = False,
              session_id: str | None = None, max_tokens: int = 64,
              timeout: float = 45.0) -> dict:
    """One chat completion through the gateway. Returns a result record."""
    payload = json.dumps({
        "model": model,
        "messages": messages,
        "max_tokens": max_tokens,
        "stream": stream,
    }).encode("utf-8")
    headers = {
        "Content-Type": "application/json",
        "Authorization": f"Bearer {API_KEY}",
        "Accept": "text/event-stream" if stream else "application/json",
    }
    # 2026-11-15 P8 收敛轮：无 session 时逐请求注入唯一会话头——风暴护栏把
    # 无 session 请求聚进一个窗口（2026-11-15 事故轮登记的盲区；mock 栈
    # 1658/min 即全拦，场景套件 0/14 实证）。真实多客户端形态=每客户端独立
    # 会话；X-Session-Id 是护栏已登记的绕开头，X-Gw-Session-Id 供网关内
    # 会话粘性使用。
    if not session_id:
        session_id = "lt-" + uuid.uuid4().hex[:12]
    headers["X-Gw-Session-Id"] = session_id
    headers["X-Session-Id"] = session_id

    rec: dict = {
        "ok": False, "status": 0, "latency_ms": 0.0, "ttfb_ms": None,
        "vendor": None, "stream": stream, "saw_done": False,
        "saw_envelope": False, "content_echo_ok": None,
        "error": None, "error_class": None, "bytes": 0,
    }
    started = time.monotonic()
    body_text_parts: list[str] = []
    try:
        conn = _conn()
        conn.timeout = timeout
        conn.request("POST", "/v1/chat/completions", body=payload, headers=headers)
        resp = conn.getresponse()
        rec["status"] = resp.status
        first_byte_at = None

        if stream:
            buf = b""
            saw_done = False
            saw_envelope = False
            while True:
                chunk = resp.read(8192)
                if not chunk:
                    break
                if first_byte_at is None:
                    first_byte_at = time.monotonic()
                    rec["ttfb_ms"] = (first_byte_at - started) * 1000.0
                rec["bytes"] += len(chunk)
                buf += chunk
                if b"data: [DONE]" in chunk:
                    saw_done = True
                # 2026-11-15 S09 下钻轮：SSE 错误帧（data: {"error":…}，含
                # 候选耗尽的 model_not_found 形态）也是结构化终态——旧分类器
                # 只认 upstream_incomplete/eof_without_done 字面量，把「错误
                # 帧后无 [DONE] 的旧网关形态」误判为静默截断。
                if (
                    b"upstream_incomplete" in chunk
                    or b"eof_without_done" in chunk
                    or b'data: {"error":' in chunk
                ):
                    saw_envelope = True
                if len(buf) > 4 * 1024 * 1024:
                    break
            rec["saw_done"] = saw_done
            rec["saw_envelope"] = saw_envelope
            body_text_parts.append(buf.decode("utf-8", errors="replace"))
        else:
            raw = resp.read()
            if raw:
                rec["bytes"] = len(raw)
                body_text_parts.append(raw.decode("utf-8", errors="replace"))
        rec["latency_ms"] = (time.monotonic() - started) * 1000.0
    except (socket.timeout, TimeoutError) as exc:
        rec["latency_ms"] = (time.monotonic() - started) * 1000.0
        rec["error"] = f"timeout: {exc}"[:160]
        rec["error_class"] = classify_error(0, rec["error"])
        _reset_conn()
        return rec
    except (ConnectionError, BrokenPipeError, http.client.HTTPException, OSError) as exc:
        rec["latency_ms"] = (time.monotonic() - started) * 1000.0
        rec["error"] = f"{type(exc).__name__}: {exc}"[:160]
        rec["error_class"] = classify_error(0, rec["error"])
        _reset_conn()
        return rec

    text = "".join(body_text_parts)
    vendor = None
    echo_ok = None
    if 200 <= rec["status"] < 300:
        m = ID_RE.search(text) or VENDOR_RE.search(text)
        if m:
            vendor = f"mock-vendor-{m.group(1)}"
        else:
            try:
                body = json.loads(text)
                vendor = body.get("_mock_identity")
                content = (body.get("choices") or [{}])[0].get("message", {}).get("content", "")
                if content:
                    m2 = VENDOR_RE.search(content)
                    if m2:
                        vendor = f"mock-vendor-{m2.group(1)}"
            except Exception:
                pass
        rec["ok"] = True
        if stream:
            rec["ok"] = rec["saw_done"] or rec["saw_envelope"]
    rec["vendor"] = vendor
    rec["error_class"] = classify_error(rec["status"], None)
    # content echo assertions are filled by callers that send a probe tag
    rec["_body_text"] = text[:4000]
    rec["content_echo_ok"] = echo_ok
    return rec


def chat_echo_ok(rec: dict, probe_tag: str) -> bool:
    """True when the reply echoed the probe tag (proves the caller's
    message reached the mock inside the request history)."""
    return probe_tag[:60] in rec.get("_body_text", "")


# ══════════════════════════════════════════════════════════════════════
# Mock control + gateway admin recovery
# ══════════════════════════════════════════════════════════════════════

def http_json(method: str, url: str, body: dict | None = None,
              headers: dict | None = None, timeout: float = 10.0):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method,
                                 headers={"Content-Type": "application/json", **(headers or {})})
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        raw = resp.read()
        return resp.status, (json.loads(raw) if raw else {})


def set_mock(name: str, mode: str, **extra) -> bool:
    payload = {"mode": mode, **extra}
    try:
        status, _ = http_json("POST", f"{MOCK_URLS[name]}/admin/state", payload)
        ok = status == 200
    except Exception as exc:
        log(f"  set_mock {name} → {mode} FAILED: {exc}")
        return False
    log(f"  mock-{name} → {mode}")
    return ok


def set_all_mocks(mode: str, **extra) -> bool:
    ok = True
    for name in MOCK_URLS:
        ok = set_mock(name, mode, **extra) and ok
    return ok


def mock_counter(name: str, key: str = "requests") -> int:
    last_exc: Exception | None = None
    # 2026-11-15 收敛轮：压测峰值下 podman DNS/连接偶发瞬时失败——单次读
    # 即 -1 会把 S05/S07 的 witness 打死（alpha_429_served=-1 实证）。三次
    # 退避重试；仍失败才返回 -1（真异常）。
    for attempt in range(3):
        try:
            _, body = http_json("GET", f"{MOCK_URLS[name]}/admin/stats", timeout=5.0)
            # 量具根修：/admin/stats 返回扁平 map（main.go snapshotCounters：
            # {"requests":N,"rate_limited":N,...}），无 "counters" 包装 ⇒ 旧
            # 读点 .get("counters", {}) 恒得 0 且不抛异常。兼容读：扁平优先。
            counters = body.get("counters") if isinstance(body.get("counters"), dict) else body
            return int(counters.get(key, 0))
        except Exception as exc:  # noqa: BLE001
            last_exc = exc
            time.sleep(0.4 * (attempt + 1))
    log(f"  mock_counter {name}.{key} FAILED after retries: {last_exc}")
    return -1


def admin_login() -> str | None:
    # 双密码回退：上一轮 bootstrap 已改密时旧密码 401 ⇒ 依次尝试。
    global ADMIN_PASSWORD
    for pw in (ADMIN_PASSWORD, ADMIN_PASSWORD + "!"):
        try:
            method, url = endpoint("auth_token")
            _, body = http_json(method, url,
                                {"username": ADMIN_USER, "password": pw})
            token = body.get("access_token") or body.get("token")
            if token:
                ADMIN_PASSWORD = pw
                return admin_ensure_password_not_required(token)
        except urllib.error.HTTPError:
            continue  # 401：试下一个密码
        except Exception as exc:
            log(f"  admin login failed: {exc}")
            return None
    log("  admin login failed: both passwords rejected")
    return None


def admin_ensure_password_not_required(token: str) -> str:
    """2026-11-15 收敛轮：种子 admin 带 must_change_password 时所有 admin API
    403「password change required before accessing other APIs」（S07 的
    admin_recover_all 八连 403 实证）⇒ 登录后自举改密一次，再重登换取
    可用 token。改密失败（非该门）时原 token 原样返回。"""
    auth = {"Authorization": f"Bearer {token}", "Content-Type": "application/json"}
    try:
        method, url = endpoint("provider_probe_state_reset", pid=95001)
        status, _ = http_json(method, url, {}, auth, timeout=5.0)
        if status == 200:
            return token  # 无改密门，直接可用
    except urllib.error.HTTPError as exc:
        if exc.code != 403:
            return token  # 非 403（端点缺失等）不归本函数管
        detail = ""
        try:
            detail = exc.read().decode(errors="replace")
        except Exception:  # noqa: BLE001
            pass
        if "password change required" not in detail:
            return token
    except Exception:  # noqa: BLE001
        return token
    # 走产品自己的改密端点，再重登
    new_pw = ADMIN_PASSWORD + "!"
    try:
        method, url = endpoint("auth_change_password")
        http_json(method, url,
                  {"old_password": ADMIN_PASSWORD, "new_password": new_pw},
                  {"Authorization": f"Bearer {token}"}, timeout=5.0)
    except Exception as exc:  # noqa: BLE001
        log(f"  admin change-password failed: {exc}")
        return token
    try:
        method, url = endpoint("auth_token")
        _, body = http_json(method, url,
                            {"username": ADMIN_USER, "password": new_pw})
        new_token = body.get("access_token") or body.get("token")
        if new_token:
            log("  admin password bootstrap done (must_change_password cleared)")
            return new_token
    except Exception as exc:  # noqa: BLE001
        log(f"  admin re-login after bootstrap failed: {exc}")
    return token


def admin_routable_summary(token: str | None, pid: int) -> dict:
    """读某供应商的绑定可路由性分组（★ 按 unavailable_reason ★）。

    ★ 为什么要它：★ 「供应商为什么没接流」有两种完全不同的答案 ——
    ★   ① **路由视图判它不可路由**（★ unavailable_reason 非空 ★）⇒ ★ DB 侧状态没恢复 ★
    ★   ② **路由视图判它可路由、但熔断器不放行**（★ 进程内状态机 ★）⇒ ★ DB 侧看不出来 ★
    ★ ⇒ ★ 不读这一份就**分不出**这两种 ⇒ ★ 而这正是 S07 归因的关键 ★
    """
    if not token:
        return {"error": "no_admin_token"}
    try:
        method, url = endpoint("provider_routable_summary", pid=pid)
        _, body = http_json(method, url, None, {"Authorization": f"Bearer {token}"}, timeout=10.0)
        return body if isinstance(body, dict) else {"raw": body}
    except Exception as exc:  # noqa: BLE001
        return {"error": str(exc)}


def admin_recover_all(token: str | None) -> dict:
    """Clear gateway-side cooldowns through the product's own admin API.

    ★ 2026-12-05（L353 轮）★：★ 这条腿改了三轮、★ 每轮都是被实测打回来的 ★

    ★ **第 1 轮（★ 上一轮之前 ★）**：★ 调 `POST /api/providers/{pid}/credentials/{cid}/recover`
    ★ —— ★ **那端点产品里不存在** ⇒ ★ 终版报告那 4 条 404 就是它 ⇒ ★ **整条腿是空操作** ★

    ★ **第 2 轮（★ L353 轮前半 ★）**：★ 改调 `reset-availability` ＋ `batch-recover` ★
    ★ —— ★ 端点都真实存在、★ 404 消失 ★
    ★ ⇒ ★ **但实测发现：★ 这条腿依然没能让故障供应商回到流量** ★
    ★   （★ alpha 在 admin 调用后 0/40、★ 35 秒后 4/40 ★）
    ★ ⇒ ★ 根因（★ 实测 ＋ 读码双向坐实 ★）：★
    ★   **熔断器是进程内状态机**（★ `internal/routeguard/routeguard.go` 包注释：★
    ★   真实熔断由 dispatch 的 credential.Manager.Allow 执行 ★）
    ★   ⇒ ★ `reset-availability`／`batch-recover` **只改 DB 侧**（★ availability_state ／
    ★   绑定可用性 ★）⇒ ★ **关不掉进程内熔断** ⇒ ★ 恢复后仍不可路由 ★
    ★   ⇒ ★ 实测佐证：★ admin 调用后 alpha 的绑定**已被判 routable（3/3）**、★
    ★   但 alpha 仍拿不到流量；★ 35 秒后熔断器自己 closed、alpha 立刻接流 ★

    ★ **第 3 轮（★ 本次 ★）**：★ 主力换成 **force-recover** ★
    ★   `POST /api/providers/credentials/{cid}/force-recover`（★ superAdmin 级 ★）
    ★   —— ★ 它走**完整恢复链**：★ DB 状态 ＋ key cache ＋
    ★   **`resetInMemoryNodeState`（★ 关掉进程内熔断 ★）** ＋ 路由缓存失效 ★
    ★   （★ 见 `admin/provider_offer_force_recover.go:738-741` ★）
    ★ ⇒ ★ 恢复腿**第一次**具备「让故障供应商重新接流」的能力 ★
    ★ ⇒ ★ 其余三个端点降级为**补充**：★ reset-availability（★ 立即 ready ★）★
    ★   ＋ batch-recover（★ 复原 auto_* 原因的绑定 ★）＋ probe-state/reset（★ 清探针退避 ★）

    ★ 且**必须记下产品回报的条数** ⇒ ★ 「端点通了但一行没动」要能被看见、★
    ★ **不能与「端点不存在」混为一谈** ★
    """
    out = {
        "providers_reset": 0,
        "availability_reset": 0,
        "force_recover_calls": 0,
        "force_recover_ok": 0,
        "batch_recover_calls": 0,
        "recovered_credentials": 0,
        "recovered_offers": 0,
        "noop_batches": 0,
        "errors": [],
    }
    if not token:
        out["errors"].append("no_admin_token")
        return out
    auth = {"Authorization": f"Bearer {token}"}
    for pid in VENDOR_IDS:
        # ── ① 逐条凭据：★ force-recover 为主力（★ 含进程内熔断复位 ★）★ ──
        try:
            method, url = endpoint("provider_credentials", pid=pid)
            _, creds = http_json(method, url, None, auth)
            cred_list = creds if isinstance(creds, list) else creds.get("credentials", creds.get("data", []))
            for cred in cred_list or []:
                cid = cred.get("id")
                if not cid:
                    continue
                try:
                    method, url = endpoint("credential_force_recover", cid=cid)
                    http_json(method, url, {}, auth)
                    out["force_recover_calls"] += 1
                    out["force_recover_ok"] += 1
                except Exception as exc:  # noqa: BLE001
                    out["errors"].append(f"force-recover-{pid}-{cid}: {exc}")
                try:
                    method, url = endpoint("credential_reset_availability", pid=pid, cid=cid)
                    http_json(method, url, {}, auth)
                    out["availability_reset"] += 1
                except Exception as exc:  # noqa: BLE001
                    out["errors"].append(f"reset-availability-{pid}-{cid}: {exc}")
        except Exception as exc:  # noqa: BLE001
            out["errors"].append(f"creds-{pid}: {exc}")
        # ── ② 逐供应商：★ 复原 auto_* 原因的绑定 ★ ──
        try:
            method, url = endpoint("provider_batch_recover", pid=pid)
            _, body = http_json(method, url, {}, auth)
            out["batch_recover_calls"] += 1
            rec_creds = int(body.get("recovered_credentials", 0) or 0)
            rec_offers = int(body.get("recovered_offers", 0) or 0)
            out["recovered_credentials"] += rec_creds
            out["recovered_offers"] += rec_offers
            if rec_creds == 0 and rec_offers == 0:
                # ★ 端点存在但一行没动 ⇒ ★ **记下来**（★ 别与「端点不存在」混同 ★）
                out["noop_batches"] += 1
        except Exception as exc:  # noqa: BLE001
            out["errors"].append(f"batch-recover-{pid}: {exc}")
        # ── ③ 清探针退避（★ 让节点能立刻被重新探测 ★）★ ──
        try:
            method, url = endpoint("provider_probe_state_reset", pid=pid)
            http_json(method, url, {}, auth)
            out["providers_reset"] += 1
        except Exception as exc:  # noqa: BLE001
            out["errors"].append(f"probe-reset-{pid}: {exc}")
    return out

def recovery_attribution(rec: dict, first_ok: float | None,
                          alpha_back: bool | None = None) -> str:
    """★ 判「这次恢复该归给谁」★（★ 2026-12-05 L353 轮 ★）。

    ★ 判据（★ 三段证据合看 ★）：
    ★   ① 管理端端点**自己回报**动了多少行（★ recovered_credentials＋recovered_offers ★）
    ★   —— ★ 为 0 ⇒ **端点通了但一行没动** ⇒ 恢复**不是**它做的 ★
    ★   ② **force-recover 成功次数**（★ 它是唯一能关掉**进程内熔断**的端点 ★）
    ★   —— ★ 它成了、★ 且很快就好 ⇒ 归因给管理端通道 ★
    ★   ③ 首次成功用时 —— ★ 冷却计时器／探针自己恢复通常要几十秒 ★
    ★ ⇒ ★ 三者合起来才能说清归因；★ **旧口径（只看「腿绿了」）根本分辨不出** ★
    """
    touched = int(rec.get("recovered_credentials", 0) or 0) + int(rec.get("recovered_offers", 0) or 0)
    forced = int(rec.get("force_recover_ok", 0) or 0)
    if first_ok is None:
        return "not_recovered"
    if forced > 0 and first_ok <= 15:
        tail = "" if alpha_back else "、★ 但故障供应商**没有**重新接流 ★"
        return f"admin_channel_restored(force_recover={forced} 次、★ 首次成功 {first_ok:.1f}s ★){tail}"
    if touched > 0:
        return f"admin_endpoint_touched_rows({touched})"
    if first_ok <= 15:
        return "fast_but_admin_endpoint_touched_nothing(=探针或计时器做的、★ 但走得太快、★ 归因存疑 ★)"
    return "not_attributed_to_admin(=网关自己的探针／冷却计时器做的 ★)"


def wait_recovery(min_streak: int = 15, min_vendors: int = 2,
                  max_wait: float = 90.0) -> tuple[bool, set[str], float | None]:
    """Poll until min_streak consecutive successes span min_vendors vendors.

    ★ 2026-12-05（L353 轮）★：★ 追加返回「**首次成功用时（秒）**」★
    ★ ⇒ ★ 因为「恢复到底是谁做的」在旧口径下**无法分辨**：★
    ★   ① 网关自己的探针／冷却计时器会自己恢复；★
    ★   ② 管理端恢复通道也会恢复 ⇒ ★ ⇒ **两者都能让这条腿变绿** ★
    ★ ⇒ ★ 现在把首次成功用时记下来 ⇒ ★ 配合端点回报的
    ★ recovered_credentials／recovered_offers ⇒ ★ 才有资格谈归因 ★
    """
    t0 = time.monotonic()
    first_ok_at: float | None = None
    deadline = time.monotonic() + max_wait
    streak = 0
    vendors: set[str] = set()
    while time.monotonic() < deadline:
        rec = chat_once(model="mock-model-fast",
                        messages=[{"role": "user", "content": f"recovery-poll-{time.time_ns()}"}],
                        max_tokens=16, timeout=20)
        if rec["ok"] and rec["vendor"]:
            if first_ok_at is None:
                first_ok_at = time.monotonic() - t0
            streak += 1
            vendors.add(rec["vendor"])
            if streak >= min_streak and len(vendors) >= min_vendors:
                return True, vendors, first_ok_at
        else:
            streak = 0
            vendors = set()
        time.sleep(1.0)
    return False, vendors, first_ok_at


# ══════════════════════════════════════════════════════════════════════
# Concurrent runner
# ══════════════════════════════════════════════════════════════════════

def run_concurrent(worker_fn, concurrency: int) -> list[dict]:
    """并发跑 worker_fn，收集每个 worker 返回的记录。

    ★ 契约（2026-12-05 收紧）：worker_fn **必须返回记录列表**。
      历史形态有两种 worker 写法同时存在：
        ① 返回列表（burst/stream 场景）；
        ② 写共享闭包 list、隐式返回 None（S12/S13/S14）。
      ② 在这里会让每个线程在收尾时抛
        TypeError: 'NoneType' object is not iterable
      ⇒ 线程带着栈回溯死掉、样本静默丢失（本轮实测 S12 打出 100 条栈回溯）。
      ⇒ 现在统一收敛成「必须返回列表」；worker 写闭包也可以，但要把自己的
        记录 return 出来，否则这里会显式报错而不是静默丢样本。
    """
    results: list[dict] = []
    lock = threading.Lock()
    violations: list[str] = []

    def wrapped(wid: int) -> None:
        try:
            local = worker_fn(wid)
        except Exception as exc:  # 线程里抛异常会静默丢样本 ⇒ 收上来
            with lock:
                violations.append(f"worker {wid} raised {exc!r}")
            return
        if local is None:
            with lock:
                violations.append(f"worker {wid} returned None (契约：必须返回记录列表)")
            return
        with lock:
            results.extend(local)

    threads = [threading.Thread(target=wrapped, args=(w,), daemon=True)
               for w in range(concurrency)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    if violations:
        raise RuntimeError("run_concurrent worker contract violated: "
                           + "; ".join(violations[:5])
                           + (f" (+{len(violations) - 5} more)" if len(violations) > 5 else ""))
    return results


def summarize(records: list[dict], label: str) -> dict:
    total = len(records)
    ok = sum(1 for r in records if r["ok"])
    lat = [r["latency_ms"] for r in records]
    ttfb = [r["ttfb_ms"] for r in records if r["ttfb_ms"] is not None]
    return {
        "label": label,
        "total": total,
        "success": ok,
        "failed": total - ok,
        "success_rate": round(ok * 100.0 / total, 2) if total else 0.0,
        "latency_ms": {
            "p50": round(percentile(lat, 50), 1),
            "p95": round(percentile(lat, 95), 1),
            "p99": round(percentile(lat, 99), 1),
            "max": round(max(lat), 1) if lat else 0.0,
            "avg": round(statistics.mean(lat), 1) if lat else 0.0,
        },
        "ttfb_p95_ms": round(percentile(ttfb, 95), 1) if ttfb else None,
        "status_codes": dict(Counter(str(r["status"]) for r in records)),
        "vendors": dict(Counter(r["vendor"] or "unknown" for r in records if r["ok"])),
        "error_classes": dict(Counter(r["error_class"] for r in records if not r["ok"])),
    }


def record(name: str, passed: bool, details: dict, notes: str = "") -> None:
    SCENARIOS.append({"scenario": name, "passed": passed, "details": details, "notes": notes})
    log(f"  ⇒ {name}: {'✅ PASS' if passed else '❌ FAIL'}")


def burst(total: int, concurrency: int, **kwargs) -> list[dict]:
    """Fire `total` requests across `concurrency` workers."""
    per = [total // concurrency] * concurrency
    for i in range(total % concurrency):
        per[i] += 1

    def worker(wid: int) -> list[dict]:
        out = []
        for _ in range(per[wid]):
            out.append(chat_once(**kwargs))
        return out

    return run_concurrent(worker, concurrency)


# ══════════════════════════════════════════════════════════════════════
# Scenarios
# ══════════════════════════════════════════════════════════════════════

def reset_clean(token: str | None) -> dict:
    set_all_mocks("healthy")
    rec = admin_recover_all(token)
    ok, vendors, first_ok = wait_recovery(min_streak=10, min_vendors=2, max_wait=60)
    rec["e2e_recovered"] = ok
    rec["vendors_seen"] = sorted(vendors)
    rec["recovery_first_ok_s"] = round(first_ok, 1) if first_ok is not None else None
    rec["recovery_attribution"] = recovery_attribution(rec, first_ok)
    return rec


def scenario_s01_baseline(quick: bool) -> None:
    log("── S01 baseline (all healthy) ──")
    token = admin_login()
    clean = reset_clean(token)
    total, conc = (100, 20) if quick else (200, 20)
    recs = burst(total, conc, model="mock-model-fast",
                 messages=[{"role": "user", "content": "s1-baseline"}], max_tokens=32)
    s = summarize(recs, "baseline")
    # 2026-12-06（owner 裁决·S01 判据冷暖分档）：「p95<5s」与「全新卷冷启动」
    # 实测矛盾——冷启动两轮 p95 7,337.2ms／5,280.7ms 恒过线，暖卷实测
    # 4,321.8ms／3,409.2ms 恒达标。判据改为暖卷口径 p95<5s；冷启动（本进程
    # 内第一次 S01，即此前没有跑过任何压测场景）单列豁免：只记录读数、
    # 不因 p95 判红（成功率与供应商命中两臂不变）。
    cold_start = not SCENARIOS  # 本轮尚未跑过任何场景 ⇒ 第一次 S01 = 冷启动
    p95_ok = s["latency_ms"]["p95"] < 5000
    passed = (s["success_rate"] >= 99.0 and (p95_ok or cold_start)
              and len(s["vendors"]) >= 2 and clean["e2e_recovered"])
    record("S01_baseline", passed, {"summary": s, "reset": clean,
                                    "cold_start": cold_start, "p95_ok": p95_ok},
           notes="全 healthy：成功率≥99%，p95<5s（暖卷口径；冷启动首跑单列豁免只记录），"
                 "≥2 个 mock 供应商被命中，管理端恢复通道可用")


def scenario_s02_single_5xx(quick: bool) -> None:
    log("── S02 single vendor 5xx failover ──")
    token = admin_login()
    reset_clean(token)
    set_mock("alpha", "server_error")
    time.sleep(1)
    total, conc = (60, 10) if quick else (120, 12)
    recs = burst(total, conc, model="mock-model-fast",
                 messages=[{"role": "user", "content": "s2-failover"}], max_tokens=32)
    s = summarize(recs, "alpha_500")
    alpha_hits = s["vendors"].get("mock-vendor-alpha", 0)
    passed = s["success_rate"] >= 90.0 and alpha_hits <= total * 0.05
    record("S02_single_5xx_failover", passed,
           {"summary": s, "alpha_success_hits": alpha_hits},
           notes="alpha 恒 500：成功率≥90% 且成功响应里 alpha 占比≤5%（failover 生效）")
    set_mock("alpha", "healthy")


def scenario_s03_consecutive_demotion(quick: bool) -> None:
    log("── S03 consecutive 5xx demotion ──")
    token = admin_login()
    reset_clean(token)
    before = mock_counter("alpha")
    set_mock("alpha", "server_error")
    time.sleep(1)
    # warm-up burst drives consecutive failures; then a second window
    total1 = 40 if quick else 60
    burst(total1, 10, model="mock-model-fast",
          messages=[{"role": "user", "content": "s3-demotion"}], max_tokens=16)
    time.sleep(2)
    total2 = 40 if quick else 60
    recs = burst(total2, 10, model="mock-model-fast",
                 messages=[{"role": "user", "content": "s3-demotion"}], max_tokens=16)
    after = mock_counter("alpha")
    s = summarize(recs, "after_demotion")
    alpha_second_window = after - before - total1
    passed = (s["success_rate"] >= 90.0 and alpha_second_window < total2 * 0.3)
    record("S03_consecutive_5xx_demotion", passed,
           {"summary": s, "alpha_requests_window1": total1, "alpha_requests_window2": alpha_second_window},
           notes="连续 5xx 后第二窗口 alpha 上游请求数骤降（降级生效），整体成功率≥90%")
    set_mock("alpha", "healthy")


def scenario_s04_slow_vendor(quick: bool) -> None:
    log("── S04 slow vendor ──")
    token = admin_login()
    reset_clean(token)
    set_mock("alpha", "slow")
    time.sleep(1)
    total, conc = (30, 8) if quick else (60, 10)
    recs = burst(total, conc, model="mock-model-fast",
                 messages=[{"role": "user", "content": "s4-slow"}], max_tokens=16, timeout=60)
    s = summarize(recs, "alpha_slow")
    alpha_share = s["vendors"].get("mock-vendor-alpha", 0) / max(1, s["success"])
    passed = s["success_rate"] >= 95.0 and alpha_share < 0.5
    record("S04_slow_vendor", passed, {"summary": s, "alpha_success_share": round(alpha_share, 3)},
           notes="alpha 5-30s 慢响应：成功率≥95% 且成功流量中 alpha 占比<50%（慢节点被规避）")
    set_mock("alpha", "healthy")


def scenario_s05_rate_limit(quick: bool) -> None:
    log("── S05 rate limit 429 ──")
    token = admin_login()
    reset_clean(token)
    before_429 = mock_counter("alpha", "rate_limited")
    set_mock("alpha", "rate_limited")
    time.sleep(1)
    total, conc = (60, 10) if quick else (120, 12)
    recs = burst(total, conc, model="mock-model-fast",
                 messages=[{"role": "user", "content": "s5-ratelimit"}], max_tokens=32)
    after_429 = mock_counter("alpha", "rate_limited")
    s = summarize(recs, "alpha_429")
    passed = (s["success_rate"] >= 90.0 and after_429 > before_429)
    record("S05_rate_limit_429", passed,
           {"summary": s, "alpha_429_served": after_429 - before_429},
           notes="alpha 恒 429：上游确实吃到了 429（计数>0）且整体成功率≥90%（限流被网关吸收）")
    set_mock("alpha", "healthy")


def scenario_s06_all_down(quick: bool) -> None:
    log("── S06 all vendors down — graceful 503 ──")
    admin_login()
    set_all_mocks("no_available")
    time.sleep(1)
    total, conc = (8, 4) if quick else (15, 5)
    started = time.monotonic()
    recs = burst(total, conc, model="mock-model-fast",
                 messages=[{"role": "user", "content": "s6-alldown"}], max_tokens=16, timeout=60)
    wall = time.monotonic() - started
    s = summarize(recs, "all_down")
    no_fake_success = all(not (r["ok"] and not r["_body_text"].strip()) for r in recs)
    statuses_ok = all(r["status"] >= 500 or r["error_class"] in ("server_error_5xx", "timeout", "connection_error") for r in recs)
    passed = (s["success_rate"] == 0.0 and wall < 90.0 and no_fake_success and statuses_ok)
    record("S06_all_down_graceful", passed, {"summary": s, "wall_s": round(wall, 1)},
           notes="全故障：0% 成功（不伪成功）、快速失败（<90s，无挂起）、状态全部为 5xx/超时族")
    set_all_mocks("healthy")


def scenario_s07_recovery(quick: bool) -> None:
    log("── S07 recovery & traffic return ──")
    token = admin_login()
    reset_clean(token)
    set_mock("alpha", "server_error")
    time.sleep(1)
    burst(60, 10, model="mock-model-fast",
          messages=[{"role": "user", "content": "s7-pre"}], max_tokens=16)
    set_mock("alpha", "healthy")
    # ★ L353 轮：★ 记下 admin 调用**前**的绑定可路由性（★ 用来对照 ★）
    before = admin_routable_summary(token, 95001)
    rec = admin_recover_all(token)
    ok, vendors, first_ok = wait_recovery(min_streak=20, min_vendors=3, max_wait=120)
    rec["recovery_first_ok_s"] = round(first_ok, 1) if first_ok is not None else None
    total, conc = (50, 10) if quick else (100, 10)
    recs = burst(total, conc, model="mock-model-fast",
                 messages=[{"role": "user", "content": "s7-post"}], max_tokens=32)
    s = summarize(recs, "post_recovery")
    alpha_back = s["vendors"].get("mock-vendor-alpha", 0) > 0
    rec["recovery_attribution"] = recovery_attribution(rec, first_ok, alpha_back)
    # ★ L353 轮：★ 记下 admin 调用**后**的绑定可路由性（★ 与「前」对照 ★）★
    after = admin_routable_summary(token, 95001)
    passed = ok and s["success_rate"] >= 99.0 and alpha_back and len(vendors) >= 3
    record("S07_recovery", passed,
           {"summary": s,
            "recovery_poll": {"ok": ok, "vendors": sorted(vendors)},
            "admin_recover": rec,
            "routable_summary_before": before,
            "routable_summary_after": after},
           notes="故障解除后：轮询恢复（≥3 供应商）+ 后续成功率≥99% + alpha 重新接流（恢复被证实，不是被永久拉黑）")


def scenario_s08_stream_integrity(quick: bool) -> None:
    log("── S08 stream integrity ──")
    token = admin_login()
    reset_clean(token)
    total, conc = (40, 10) if quick else (100, 20)

    def worker_fn() -> list[dict]:
        def gen(wid: int) -> list[dict]:
            return []
        return gen

    per = [total // conc] * conc
    for i in range(total % conc):
        per[i] += 1

    def worker(wid: int) -> list[dict]:
        out = []
        for _ in range(per[wid]):
            out.append(chat_once(model="mock-model-stream",
                                 messages=[{"role": "user", "content": "s8-stream"}],
                                 stream=True, max_tokens=48, timeout=60))
        return out

    recs = run_concurrent(worker, conc)
    s = summarize(recs, "stream")
    done_rate = sum(1 for r in recs if r["saw_done"]) / max(1, total)
    passed = s["success_rate"] >= 99.0 and done_rate >= 0.99
    record("S08_stream_integrity", passed,
           {"summary": s, "done_rate": round(done_rate, 4)},
           notes="SSE：成功率≥99% 且 [DONE] 完整率≥99%（无静默截断）")


def scenario_s09_broken_stream(quick: bool) -> None:
    log("── S09 broken stream (committed EOF) ──")
    token = admin_login()
    reset_clean(token)
    set_mock("alpha", "broken_stream")
    set_mock("beta", "broken_stream")
    time.sleep(1)
    total = 20 if quick else 40
    recs = burst(total, 8, model="mock-model-stream",
                 messages=[{"role": "user", "content": "s9-broken"}],
                 stream=True, max_tokens=32, timeout=60)
    s = summarize(recs, "broken_stream")
    terminated = sum(1 for r in recs if r["saw_done"] or r["saw_envelope"])
    envelopes = sum(1 for r in recs if r["saw_envelope"])
    healthy_failovers = sum(1 for r in recs if r["ok"] and r["vendor"] in ("mock-vendor-gamma", "mock-vendor-delta"))
    truncated_silent = sum(1 for r in recs if not r["saw_done"] and not r["saw_envelope"] and r["status"] == 200)
    passed = (terminated == total and truncated_silent == 0
              and (envelopes > 0 or healthy_failovers > 0))
    record("S09_broken_stream", passed,
           {"summary": s, "terminated": terminated, "envelopes": envelopes,
            "healthy_failovers": healthy_failovers, "silent_truncations": truncated_silent},
           notes="断流：每条响应都被终止（[DONE] 或 upstream_incomplete 信封），零静默截断；信封与 failover 两路至少一路出现")
    set_mock("alpha", "healthy")
    set_mock("beta", "healthy")


def scenario_s10_flaky(quick: bool) -> None:
    log("── S10 flaky vendor ──")
    token = admin_login()
    reset_clean(token)
    set_mock("alpha", "flaky")
    time.sleep(1)
    total, conc = (80, 16) if quick else (200, 20)
    recs = burst(total, conc, model="mock-model-fast",
                 messages=[{"role": "user", "content": "s10-flaky"}], max_tokens=32, timeout=60)
    s = summarize(recs, "flaky")
    passed = s["success_rate"] >= 85.0
    record("S10_flaky_vendor", passed, {"summary": s},
           notes="alpha 50% 抖动失败：整体成功率≥85%（重试+failover 吸收）")
    set_mock("alpha", "healthy")


def scenario_s11_chaos_mixed(quick: bool) -> None:
    log("── S11 chaos: mixed fault modes ──")
    token = admin_login()
    reset_clean(token)
    set_mock("alpha", "server_error")
    set_mock("beta", "slow")
    set_mock("gamma", "flaky")
    set_mock("delta", "healthy")
    time.sleep(1)
    total, conc = (60, 12) if quick else (150, 15)
    recs = burst(total, conc, model="mock-model-fast",
                 messages=[{"role": "user", "content": "s11-chaos"}], max_tokens=32, timeout=60)
    s = summarize(recs, "chaos")
    delta_share = s["vendors"].get("mock-vendor-delta", 0) / max(1, s["success"])
    passed = s["success_rate"] >= 80.0 and delta_share >= 0.3
    record("S11_chaos_mixed", passed,
           {"summary": s, "delta_success_share": round(delta_share, 3)},
           notes="混合故障（500/慢/抖动/健康并存）：成功率≥80%，健康节点 delta 承接≥30% 成功流量")
    set_all_mocks("healthy")


def scenario_s12_burst_high_concurrency(quick: bool) -> None:
    log("── S12 high-concurrency burst ──")
    token = admin_login()
    reset_clean(token)
    if quick:
        total, conc = (400, 50)
    else:
        total, conc = (2000, 100)
    long_prompt = "context-token-" * 400  # ~5.6KB per request for the long model

    def make_payload(i: int) -> dict:
        if i % 4 == 3:
            return dict(model="mock-model-long",
                        messages=[{"role": "user", "content": f"s12-long-{i} {long_prompt}"}],
                        max_tokens=64, timeout=60)
        return dict(model="mock-model-fast",
                    messages=[{"role": "user", "content": f"s12-fast-{i}"}],
                    max_tokens=32, timeout=60)

    payloads = [make_payload(i) for i in range(total)]
    idx = {"n": 0}
    lock = threading.Lock()

    def worker(wid: int) -> list[dict]:
        out: list[dict] = []
        while True:
            with lock:
                i = idx["n"]
                idx["n"] += 1
            if i >= total:
                return out
            out.append(chat_once(**payloads[i]))

    started = time.monotonic()
    recs = run_concurrent(worker, conc)
    wall = time.monotonic() - started
    s = summarize(recs, "burst")
    rps = total / max(wall, 0.001)
    vendors_all = len(s["vendors"]) >= 4
    passed = (s["success_rate"] >= 99.0 and s["latency_ms"]["p95"] < 5000 and vendors_all)
    record("S12_burst_high_concurrency", passed,
           {"summary": s, "concurrency": conc, "wall_s": round(wall, 1), "rps": round(rps, 1)},
           notes=f"高压突发 {total}@c{conc}（25% 长上下文 ~5.6KB）：成功率≥99%，p95<5s，4 家 mock 全部命中")


def scenario_s13_long_session(quick: bool) -> None:
    log("── S13 long multi-turn sessions ──")
    token = admin_login()
    reset_clean(token)
    sessions_n = 4 if quick else 10
    rounds = 10 if quick else 25
    fault_at_round = max(2, rounds // 3)
    heal_at_round = max(4, rounds * 2 // 3)

    sessions = [f"mock-stress-sess-{i:03d}-{int(time.time())}" for i in range(sessions_n)]
    histories: dict[str, list[dict]] = {sid: [] for sid in sessions}
    state = {"alpha_faulted": False, "healed": True}
    slock = threading.Lock()

    def round_tag(sid: str, r: int) -> str:
        return f"p{int(time.time()*1000)%100000000000}{r:02d}{os.urandom(3).hex()}"

    def run_session(worker_id: int) -> list[dict]:
        sid = sessions[worker_id % len(sessions)]
        out: list[dict] = []
        for r in range(1, rounds + 1):
            with slock:
                if r == fault_at_round and not state["alpha_faulted"]:
                    state["alpha_faulted"] = True
                    set_mock("alpha", "server_error")
                if r == heal_at_round and state["alpha_faulted"]:
                    state["healed"] = False
                    set_mock("alpha", "healthy")
            tag = round_tag(sid, r)
            hist = histories[sid]
            hist.append({"role": "user", "content": tag})
            rec = chat_once(model="mock-model-fast", messages=list(hist),
                            session_id=sid, max_tokens=64, timeout=60)
            rec["session"] = sid
            rec["round"] = r
            rec["probe_tag"] = tag
            rec["echo_ok"] = chat_echo_ok(rec, tag)
            # only keep successful assistant turns in history (client-SDK semantics)
            if rec["ok"] and rec["echo_ok"]:
                hist.append({"role": "assistant", "content": rec["_body_text"][:200]})
            out.append(rec)
        return out

    results = run_concurrent(run_session, sessions_n)
    s = summarize(results, "long_session")
    total = len(results)
    echo_rate = sum(1 for r in results if r["echo_ok"]) / max(1, total)
    by_session: dict[str, dict] = {}
    for r in results:
        agg = by_session.setdefault(r["session"], {"rounds": 0, "ok": 0, "vendors": Counter(), "first_ok_vendor": None})
        agg["rounds"] += 1
        if r["ok"]:
            agg["ok"] += 1
            agg["vendors"][r["vendor"] or "unknown"] += 1
            if agg["first_ok_vendor"] is None:
                agg["first_ok_vendor"] = r["vendor"]
    completed = sum(1 for agg in by_session.values() if agg["rounds"] == rounds)
    during_fault = [r for r in results if fault_at_round <= r["round"] < heal_at_round]
    fault_s = summarize(during_fault, "during_fault") if during_fault else {"success_rate": 100.0}
    passed = (s["success_rate"] >= 95.0 and completed == sessions_n
              and echo_rate >= 0.95 and fault_s["success_rate"] >= 60.0)
    record("S13_long_session_multiturn", passed, {
        "summary": s,
        "echo_rate": round(echo_rate, 4),
        "sessions_completed": f"{completed}/{sessions_n}",
        "sessions_detail": {
            sid: {"ok": agg["ok"], "rounds": agg["rounds"], "vendors": dict(agg["vendors"])}
            for sid, agg in by_session.items()
        },
        "during_fault_window": {k: v for k, v in fault_s.items() if k != "vendors"},
        "fault_round": fault_at_round, "heal_round": heal_at_round,
    }, notes=(f"{sessions_n} 会话 × {rounds} 轮真实多轮（历史全量上送，会话头粘性）："
              "整体成功率≥95%，全部会话跑满轮数，上下文回显率≥95%（历史确实到达上游），"
              f"故障窗口内（第 {fault_at_round} 轮注入 alpha 500）成功率≥60%，其余流量 failover 兜住"))


def scenario_s14_soak(quick: bool) -> None:
    log("── S14 sustained soak + leak watch ──")
    token = admin_login()
    reset_clean(token)
    duration = 30 if quick else 120
    conc = 20 if quick else 50
    started = time.monotonic()
    deadline = started + duration
    results: list[dict] = []
    lock = threading.Lock()
    counter = {"n": 0}

    def worker(wid: int) -> list[dict]:
        sid = f"soak-{wid:03d}"
        out: list[dict] = []
        while time.monotonic() < deadline:
            with lock:
                i = counter["n"]
                counter["n"] += 1
            stream = (i % 5 == 4)
            rec = chat_once(model="mock-model-stream" if stream else "mock-model-fast",
                            messages=[{"role": "user", "content": f"soak-{i}"}],
                            stream=stream, session_id=sid,
                            max_tokens=48 if stream else 32, timeout=60)
            out.append(rec)
        return out

    results = run_concurrent(worker, conc)
    wall = time.monotonic() - started
    s = summarize(results, "soak")
    rps = len(results) / max(wall, 0.001)
    try:
        status, health = http_json("GET", f"{GATEWAY}/healthz", timeout=5)
        gw_ok = status == 200
    except Exception as exc:
        gw_ok = False
        health = {"error": str(exc)}
    passed = s["success_rate"] >= 99.0 and gw_ok
    record("S14_sustained_soak", passed,
           {"summary": s, "duration_s": round(wall, 1), "concurrency": conc,
            "rps": round(rps, 1), "gateway_health_after": health},
           notes=f"持续 {duration}s @ c{conc} 混合流式/非流式：成功率≥99%，结束后 /healthz 仍健康")


SCENARIO_IMPL = {
    "S01": scenario_s01_baseline,
    "S02": scenario_s02_single_5xx,
    "S03": scenario_s03_consecutive_demotion,
    "S04": scenario_s04_slow_vendor,
    "S05": scenario_s05_rate_limit,
    "S06": scenario_s06_all_down,
    "S07": scenario_s07_recovery,
    "S08": scenario_s08_stream_integrity,
    "S09": scenario_s09_broken_stream,
    "S10": scenario_s10_flaky,
    "S11": scenario_s11_chaos_mixed,
    "S12": scenario_s12_burst_high_concurrency,
    "S13": scenario_s13_long_session,
    "S14": scenario_s14_soak,
}


# ══════════════════════════════════════════════════════════════════════
# preflight + report
# ══════════════════════════════════════════════════════════════════════

def preflight() -> tuple[bool, dict]:
    info: dict = {"gateway": GATEWAY}
    try:
        status, health = http_json("GET", f"{GATEWAY}/healthz", timeout=5)
        info["gateway_healthz"] = health if status == 200 else f"http-{status}"
    except Exception as exc:
        info["gateway_healthz"] = f"error: {exc}"
        return False, info
    for name, base in MOCK_URLS.items():
        try:
            _, body = http_json("GET", f"{base}/healthz", timeout=5)
            info[f"mock_{name}"] = body.get("mode", "?")
        except Exception as exc:
            info[f"mock_{name}"] = f"error: {exc}"
            return False, info
    rec = chat_once(model="mock-model-fast",
                    messages=[{"role": "user", "content": "preflight"}], max_tokens=16, timeout=30)
    info["e2e_smoke"] = {"ok": rec["ok"], "vendor": rec["vendor"], "status": rec["status"],
                         "error": rec["error"]}
    if not rec["ok"]:
        log(f"  E2E smoke FAILED: status={rec['status']} err={rec['error']}")
        log(f"  body head: {rec.get('_body_text', '')[:300]}")
    return bool(rec["ok"]), info


def write_report(env_info: dict, migration_ledger: str = "") -> Path:
    REPORT_DIR.mkdir(parents=True, exist_ok=True)
    ts = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    total_pass = sum(1 for r in SCENARIOS if r["passed"])
    md = ["# Mock-Only Gateway 压测报告（生产 cmd/gateway + 假想供应商）", ""]
    md.append(f"**时间**: {env_info.get('timestamp', '')}  ")
    md.append(f"**网关**: `{GATEWAY}`  ")
    md.append(f"**平台**: {env_info.get('platform', '')}  ")
    md.append("")
    md.append("| 场景 | 结果 |")
    md.append("|------|------|")
    for r in SCENARIOS:
        md.append(f"| {r['scenario']} | {'✅ 通过' if r['passed'] else '❌ 失败'} |")
    md.append(f"| **合计** | **{total_pass}/{len(SCENARIOS)} 通过** |")
    md.append("")
    md.append("## PG 初始化迁移失败台账（非致命，如实记录）")
    md.append("")
    md.append(f"- **台账来源**: `{env_info.get('migration_ledger_source', '(未记录)')}`")
    md.append(f"- **来源口径**: `{env_info.get('migration_ledger_origin', '(未记录)')}` —— "
              f"{env_info.get('migration_ledger_origin_label', '(未记录)')}")
    md.append(f"- **采集时刻**: `{env_info.get('migration_ledger_collected_at') or '(无)'}`"
              f"　|　**卷标识**: `{env_info.get('migration_ledger_volume_id') or '(无)'}`")
    md.append(f"- **是否采集到**: {'是' if env_info.get('migration_ledger_present') else '否 ⇒ **未采集**（★ 与「采集到 0 条」是两回事 ★）'}")
    md.append(f"- **台账文件 mtime**: `{env_info.get('migration_ledger_mtime') or '(无)'}`")
    count = env_info.get("migration_failures")
    md.append(f"- **失败迁移条数**: {count if count is not None else '**未采集**（★ 无法判定 ★）'}")
    md.append("")
    md.append("```text")
    md.append(
        (migration_ledger.strip() or "(采集到：0 条)")
        if env_info.get("migration_ledger_present")
        else "(未采集：台账文件不在 ⇒ 报告无法判定迁移失败条数)"
    )
    md.append("```")
    md.append("")
    for r in SCENARIOS:
        md.append(f"## {r['scenario']}")
        md.append("")
        if r["notes"]:
            md.append(f"**判定标准**: {r['notes']}")
            md.append("")
        md.append("```json")
        md.append(json.dumps(r["details"], ensure_ascii=False, indent=2))
        md.append("```")
        md.append("")
    md_path = REPORT_DIR / f"mock-only-{ts}.md"
    md_path.write_text("\n".join(md), encoding="utf-8")
    json_path = REPORT_DIR / f"mock-only-{ts}.json"
    json_path.write_text(json.dumps({"env": env_info, "results": SCENARIOS},
                                    ensure_ascii=False, indent=2), encoding="utf-8")
    # stable-name copy for tooling
    (REPORT_DIR / "latest.json").write_text(
        json.dumps({"env": env_info, "results": SCENARIOS}, ensure_ascii=False, indent=2),
        encoding="utf-8")
    return md_path


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--scenarios", default=",".join(SCENARIO_IMPL),
                        help="comma list like S01,S12,S13")
    parser.add_argument("--quick", action="store_true", help="reduced counts for iteration")
    args = parser.parse_args()

    selected = [s.strip().upper() for s in args.scenarios.split(",") if s.strip()]
    for s in selected:
        if s not in SCENARIO_IMPL:
            print(f"unknown scenario: {s}; valid: {','.join(SCENARIO_IMPL)}", file=sys.stderr)
            return 2

    import platform
    env_info = {
        "timestamp": datetime.now(timezone.utc).isoformat(),
        "gateway": GATEWAY,
        "platform": f"{platform.system()} {platform.machine()} py{platform.python_version()}",
    }

    log("── preflight ──")
    ok, info = preflight()
    env_info["preflight"] = info
    if not ok:
        log("preflight failed — aborting (see preflight info above)")
        write_report(env_info)
        return 2
    log(f"  preflight ok: {json.dumps(info, ensure_ascii=False)}")

    # ★ 台账读数（★ 三态口径：★ 采集到 N 条 / 采集到 0 条 / 未采集 ★）
    # ★ 与起栈脚本 `tests/mock-system-test/migration-ledger.sh` **同一口径** ★
    ledger_env, ledger = migration_ledger_env()
    env_info.update(ledger_env)
    ledger_info = read_migration_ledger()
    if ledger_info["present"]:
        log(f"  migration failure ledger: {ledger_info['count']} entries "
            f"(source: {ledger_info['source']}; recorded in report)")
    else:
        log(f"  migration failure ledger: NOT COLLECTED ({ledger_info['path']} absent) "
            f"⇒ 报告写「未采集」而不是「0 条」")

    for sid in selected:
        SCENARIO_IMPL[sid](args.quick)
        set_all_mocks("healthy")
        time.sleep(2)

    report = write_report(env_info, ledger)
    passed_n = sum(1 for r in SCENARIOS if r["passed"])
    log(f"报告: {report}")
    log(f"测试完成: {passed_n}/{len(SCENARIOS)} 通过")
    return 0 if passed_n == len(SCENARIOS) else 1


if __name__ == "__main__":
    sys.exit(main())

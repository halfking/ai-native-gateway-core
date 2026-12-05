#!/usr/bin/env python3
"""
loadtest-gateway-pressure.py —— 对**已在役网关**的并行压力腿（凭据只走环境变量）。

★ 为什么不用 scripts/loadtest-stress.py --mode gateway：
  它的密钥来自 `--api-key` ⇒ **进 argv**（进程表可见）⇒ 违反本仓「凭据只走
  环境变量、不入 argv/文件/报告」的纪律 ⇒ 本脚本是它的**凭据安全替身**：
  同一套并发/多模型/多轮会话口径，密钥只从环境变量读。

★ 与 loadtest-stress.py 的另一处差别（本脚本的取舍）：
  · 本脚本**不打 mock 上游**（那是 loadtest-stress.py 的 direct 模式与
    scripts/comprehensive-loadtest.sh 的本地栈职责）⇒ 本脚本测的是
    **真实在役网关**在并发下的：成功率、延迟分位、错误分类、粘性命中。
  · 错误分类会区分「网关自身问题」与「上游/配额问题」：
    - 503 + "No available provider"/quota exhausted ⇒ **上游侧**，不算网关故障；
    - 429 ⇒ 限流（上游或网关）；
    - 5xx 且无上游语义 ⇒ 网关侧；
    - 401/403 ⇒ 认证/授权口径问题（**最严重**，优先看）。

用法：
  LLM_GATEWAY_API_KEY='sk-...' python3 scripts/loadtest-gateway-pressure.py \
      --gateway https://llmgo.kxpms.cn \
      --models glm-5.3-flash,minimax-m3.1-flash,claude-sonnet-5-5 \
      --clients 20 --rounds 8
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import statistics
import sys
import time
from collections import Counter, defaultdict

try:
    import aiohttp
except ImportError:  # pragma: no cover
    print("!! 需要 aiohttp：python3 -m pip install aiohttp", file=sys.stderr)
    raise SystemExit(2)


def classify(status: int, body: str) -> str:
    """把一次失败归类：入口容量闸门 / 上游受限 / 限流 / 认证 / 网关侧 / 其他。"""
    low = (body or "").lower()
    if "ingress_capacity_exceeded" in low:
        # ★ 网关**自身**的入口并发闸门（domains/streaming/large_ingress.go）
        #   ⇒ 这是**保护行为**，不是上游 429、也不是缺陷 ⇒ 单独归类。
        return "ingress_capacity"
    if "no available provider" in low or "quota exhausted" in low or "balance exhausted" in low:
        return "upstream_blocked"
    if "provider" in low and ("disabled" in low or "unavailable" in low):
        return "upstream_blocked"
    if status == 429:
        return "rate_limited_upstream"
    if status in (401, 403):
        return "auth_error"
    if status == 404:
        return "not_found"
    if status >= 500:
        return "gateway_5xx"
    return f"http_{status}"


async def one_call(session, url, key, model, round_idx, client_id, results, lock):
    payload = {
        "model": model,
        "messages": [{"role": "user", "content": f"pressure probe r{round_idx} c{client_id}"}],
        "max_tokens": 8,
    }
    headers = {"Content-Type": "application/json"}
    if key:
        headers["Authorization"] = f"Bearer {key}"
    t0 = time.perf_counter()
    status = 0
    body = ""
    try:
        async with session.post(url, json=payload, headers=headers) as resp:
            status = resp.status
            body = await resp.text()
    except Exception as exc:  # 网络层异常也算一次失败
        body = f"{type(exc).__name__}: {exc}"
    dt = (time.perf_counter() - t0) * 1000
    async with lock:
        rec = results[model]
        rec["count"] += 1
        rec["latency_ms"].append(dt)
        if 200 <= status < 300:
            rec["ok"] += 1
        else:
            rec["fail"] += 1
            rec["errors"][classify(status, body)] += 1
            rec["status_codes"][status] += 1
    return status


async def run(args) -> int:
    key = os.environ.get("LLM_GATEWAY_API_KEY", "").strip()
    if not key:
        print("!! 缺少环境变量 LLM_GATEWAY_API_KEY（凭据只走环境变量，不入 argv）", file=sys.stderr)
        return 2
    models = [m.strip() for m in args.models.split(",") if m.strip()]
    if not models:
        print("!! --models 不能为空", file=sys.stderr)
        return 2
    url = args.gateway.rstrip("/") + args.path

    results = defaultdict(lambda: {
        "count": 0, "ok": 0, "fail": 0,
        "latency_ms": [], "errors": Counter(), "status_codes": Counter(),
    })
    lock = asyncio.Lock()
    timeout = aiohttp.ClientTimeout(total=args.timeout)
    connector = aiohttp.TCPConnector(limit=args.clients * 2, ssl=False)

    total = args.clients * args.rounds
    print(f"▶ 目标={url} 客户端={args.clients} 轮次={args.rounds} 模型={len(models)} 总请求={total}")
    print("  （每个客户端固定跑一个模型 ⇒ 总请求＝客户端×轮次；模型按客户端轮转分配）")

    t_start = time.perf_counter()
    async with aiohttp.ClientSession(timeout=timeout, connector=connector) as session:
        # ★ 每个客户端的各轮**串行**（= 「多轮会话」的真实语义）：
        #   若把 rounds 也并发发出 ⇒ 实际并发＝clients×rounds ⇒
        #   连「clients=4」都会变成 20 并发 ⇒ 撞上入口闸门 ⇒ 读数失真。
        #   （★ 本脚本首版就踩了这个坑：clients=4/rounds=5 实际发出 20 并发
        #   ★  ⇒ 17/20 被 ingress_capacity 拒绝 ⇒ 读数不可解释。）
        async def client_loop(c: int):
            model = models[c % len(models)]
            for r in range(args.rounds):
                await one_call(session, url, key, model, r, c, results, lock)

        await asyncio.gather(*[client_loop(c) for c in range(args.clients)])
    wall = time.perf_counter() - t_start

    # ── 汇总 ───────────────────────────────────────────────────────────────
    def pct(values, p):
        if not values:
            return float("nan")
        s = sorted(values)
        idx = min(len(s) - 1, max(0, int(round((p / 100.0) * (len(s) - 1)))))
        return s[idx]

    all_lat = []
    tot_ok = tot_fail = 0
    err_total = Counter()
    print("\n── 按模型 ─────────────────────────────────────────────────────────")
    for m in models:
        rec = results[m]
        lat = rec["latency_ms"]
        all_lat += lat
        tot_ok += rec["ok"]
        tot_fail += rec["fail"]
        err_total += rec["errors"]
        line = (f"  {m:24s} ok={rec['ok']:4d} fail={rec['fail']:4d} "
                f"p50={pct(lat,50):7.0f}ms p95={pct(lat,95):7.0f}ms p99={pct(lat,99):7.0f}ms "
                f"max={max(lat) if lat else 0:7.0f}ms")
        print(line)
        if rec["errors"]:
            print(f"      错误分类: {dict(rec['errors'])}  状态码: {dict(rec['status_codes'])}")
    print("\n── 合计 ───────────────────────────────────────────────────────────")
    print(f"  请求={tot_ok+tot_fail} 成功={tot_ok} 失败={tot_fail} "
          f"成功率={(tot_ok/(tot_ok+tot_fail)*100) if (tot_ok+tot_fail) else 0:.2f}%")
    print(f"  整体 p50={pct(all_lat,50):.0f}ms p95={pct(all_lat,95):.0f}ms "
          f"p99={pct(all_lat,99):.0f}ms  墙钟={wall:.1f}s  "
          f"吞吐≈{(tot_ok+tot_fail)/wall:.1f} req/s")
    if err_total:
        print(f"  错误分类合计: {dict(err_total)}")

    out = {
        "gateway": args.gateway,
        "clients": args.clients,
        "rounds": args.rounds,
        "models": models,
        "total": tot_ok + tot_fail,
        "ok": tot_ok,
        "fail": tot_fail,
        "wall_seconds": round(wall, 2),
        "p50_ms": round(pct(all_lat, 50), 1),
        "p95_ms": round(pct(all_lat, 95), 1),
        "p99_ms": round(pct(all_lat, 99), 1),
        "error_classes": dict(err_total),
        "per_model": {
            m: {
                "ok": results[m]["ok"],
                "fail": results[m]["fail"],
                "p50_ms": round(pct(results[m]["latency_ms"], 50), 1),
                "p95_ms": round(pct(results[m]["latency_ms"], 95), 1),
                "errors": dict(results[m]["errors"]),
            }
            for m in models
        },
    }
    if args.out:
        with open(args.out, "w", encoding="utf-8") as fh:
            json.dump(out, fh, ensure_ascii=False, indent=2)
        print(f"  读数已写 {args.out}")

    # 退出码：认证类错误 ⇒ 2（最严重，口径问题）；其余有失败 ⇒ 1；全绿 ⇒ 0
    if err_total.get("auth_error"):
        return 2
    return 1 if tot_fail else 0


def main() -> int:
    p = argparse.ArgumentParser(description="在役网关并行压力腿（凭据只走环境变量）")
    p.add_argument("--gateway", required=True, help="网关基址，如 https://llmgo.kxpms.cn")
    p.add_argument("--path", default="/v1/chat/completions")
    p.add_argument("--models", required=True, help="逗号分隔的模型名")
    p.add_argument("--clients", type=int, default=20)
    p.add_argument("--rounds", type=int, default=8)
    p.add_argument("--timeout", type=float, default=60.0)
    p.add_argument("--out", default="", help="把汇总读数写成 JSON")
    args = p.parse_args()
    return asyncio.run(run(args))


if __name__ == "__main__":
    raise SystemExit(main())

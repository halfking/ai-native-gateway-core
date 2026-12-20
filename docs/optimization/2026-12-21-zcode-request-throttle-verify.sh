#!/usr/bin/env bash
# ★ 2026-12-21（审计轮 · L448 · F4）：**ZCode 客户端限流指南代码的可执行验证** ★
#
# ★ 为什么需要这个脚本 ★
#	《ZCode 客户端限流与请求队列化实施指南》里的 TypeScript 此前**只交付了代码、
#	从未编译、从未运行** ⇒ 属于"看起来对"的交付形态。本脚本把它变成**可复跑证据**：
#	① 从指南 Markdown **抽取**第一个 ```typescript 代码块（保证与指南同源、不会漂移）；
#	② `tsc --noEmit` 类型检查；
#	③ 编译成 JS；
#	④ 跑 Node 行为测试：令牌桶速率/突发、优先级队列出队序、AbortSignal 取消、
#	   429 重试计数与 Retry-After 退避；
#	⑤ 输出断言摘要（PASS/FAIL）。
#
# ★ 用法 ★
#	bash docs/optimization/2026-12-21-zcode-request-throttle-verify.sh
#
# ★ 退出码 ★：0 = 全部通过；1 = 有断言失败或工具缺失（缺工具时**显式失败**，不静默跳过）。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
GUIDE="${SCRIPT_DIR}/2026-12-21-ZCode客户端限流与请求队列化实施指南.md"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/zcode-throttle-verify.XXXXXX")"
trap 'rm -rf "${WORK}"' EXIT

echo "== 仓库: ${REPO_ROOT}"
echo "== 指南: ${GUIDE}"
[ -f "${GUIDE}" ] || { echo "FAIL: 找不到指南文件"; exit 1; }

# ── 定位 TypeScript 编译器 ───────────────────────────────────────────────
TSC=""
for cand in "${REPO_ROOT}/frontend/node_modules/.bin/tsc" "${REPO_ROOT}/web/node_modules/.bin/tsc" "$(command -v tsc 2>/dev/null || true)"; do
  if [ -n "${cand}" ] && [ -x "${cand}" ]; then TSC="${cand}"; break; fi
done
if [ -z "${TSC}" ]; then
  echo "FAIL: 找不到 tsc（frontend/node_modules/.bin/tsc 或全局 tsc）"
  echo "      先跑一次 cd frontend && CI=true pnpm install --frozen-lockfile"
  exit 1
fi
echo "== tsc: ${TSC}"

# ── ① 抽取指南里的第一个 typescript 代码块 ─────────────────────────────
python3 - "${GUIDE}" "${WORK}/request-throttle.ts" << 'PYEOF'
import pathlib, re, sys
guide = pathlib.Path(sys.argv[1])
out = pathlib.Path(sys.argv[2])
text = guide.read_text(encoding='utf-8')
blocks = re.findall(r'```typescript\n(.*?)```', text, re.S)
if not blocks:
    print("FAIL: 指南里没有 ```typescript 代码块")
    sys.exit(1)
out.write_text(blocks[0], encoding='utf-8')
print(f"== 抽取 TS: {len(blocks[0])} 字节（指南共 {len(blocks)} 个 typescript 块，取第 1 个）")
PYEOF

# ── ② 类型检查 ─────────────────────────────────────────────────────────
echo "== [1/3] tsc --noEmit"
"${TSC}" --noEmit --skipLibCheck --target es2022 --lib es2022,dom --module esnext \
  "${WORK}/request-throttle.ts"
echo "   PASS: 类型检查通过"

# ── ③ 编译成 JS ────────────────────────────────────────────────────────
echo "== [2/3] 编译为 JS"
"${TSC}" --skipLibCheck --target es2022 --lib es2022,dom --module commonjs \
  --outDir "${WORK}/out" "${WORK}/request-throttle.ts"

# ── ④ 行为测试 ─────────────────────────────────────────────────────────
echo "== [3/3] Node 行为测试"
cat > "${WORK}/behavior.test.cjs" << 'JSEOF'
const assert = require('assert');
const path = require('path');
const mod = require(path.join(process.argv[2], 'request-throttle.js'));

const checks = [];
function check(name, fn) { checks.push([name, fn]); }

// ── 1) 令牌桶：容量 10、速率 10/min ────────────────────────────────────
check('令牌桶：窗口内封顶（放 10 个后第 11 个被拒）', () => {
  let now = 0;
  const b = new mod.TokenBucket(10, 10, () => now);
  for (let i = 0; i < 10; i++) assert.strictEqual(b.tryTake(), true);
  assert.strictEqual(b.tryTake(), false);
});

check('令牌桶：6 秒后恢复 1 个令牌（10/min ⇒ 1 个/6s）', () => {
  let now = 0;
  const b = new mod.TokenBucket(10, 10, () => now);
  for (let i = 0; i < 10; i++) b.tryTake();
  now = 5_999;
  assert.strictEqual(b.tryTake(), false);
  now = 6_000;
  assert.strictEqual(b.tryTake(), true);
});

check('令牌桶：msUntilNextToken 正确', () => {
  let now = 0;
  const b = new mod.TokenBucket(10, 10, () => now);
  for (let i = 0; i < 10; i++) b.tryTake();
  assert.strictEqual(b.msUntilNextToken(), 6_000);
});

// ── 2) 队列：high 优先于 normal、同优先级 FIFO ────────────────────────
check('优先级队列：high 先于 normal、同级 FIFO', async () => {
  // ★ 用真实时钟（不冻结）★：令牌桶按真实时间补充，冻结时钟会让令牌永不补充。
  const bucket = new mod.TokenBucket(600, 1); // 1 个/100ms，容量 1
  bucket.tryTake();                             // 耗尽令牌 ⇒ 后续只能排队
  const q = new mod.RequestQueue({
    throttle: { ...mod.DEFAULT_THROTTLE_CONFIG, maxConcurrent: 1 },
    bucket,
  });
  const order = [];
  const mk = (name) => async () => { order.push(name); return new Response('ok'); };
  q.enqueue(mk('n1'), 'normal');
  q.enqueue(mk('n2'), 'normal');
  q.enqueue(mk('h1'), 'high');
  await new Promise((r) => setTimeout(r, 400));
  assert.deepStrictEqual(order, ['h1', 'n1', 'n2'], '实际: ' + JSON.stringify(order));
});

// ── 3) AbortSignal：排队中取消 ───────────────────────────────────────
check('AbortSignal：排队中取消立即 reject AbortError', async () => {
  const bucket = new mod.TokenBucket(1, 1, Date.now);
  bucket.tryTake();
  const q = new mod.RequestQueue({
    throttle: { ...mod.DEFAULT_THROTTLE_CONFIG, maxConcurrent: 1 },
    bucket,
  });
  const ac = new AbortController();
  const p = q.enqueue(async () => new Response('ok'), 'normal', ac.signal);
  ac.abort();
  let err = null;
  try { await p; } catch (e) { err = e; }
  assert.ok(err && err.name === 'AbortError', '实际: ' + (err && err.name));
});

// ── 4) 队列超时 ──────────────────────────────────────────────────────
check('队列超时：抛 QueueTimeoutError', async () => {
  const bucket = new mod.TokenBucket(1, 1, Date.now);
  bucket.tryTake();
  const q = new mod.RequestQueue({
    throttle: { ...mod.DEFAULT_THROTTLE_CONFIG, maxQueueWaitMs: 30 },
    bucket,
  });
  const p = q.enqueue(async () => new Response('ok'), 'normal');
  let err = null;
  try { await p; } catch (e) { err = e; }
  assert.ok(err instanceof mod.QueueTimeoutError, '实际: ' + (err && err.name));
});

// ── 5) fetch 包装器：429 ⇒ 读 Retry-After 重试 ⇒ 最终 200 ────────────
check('fetch 包装器：429 ⇒ 读 Retry-After 重试 ⇒ 最终 200', async () => {
  let calls = 0;
  const fakeFetch = async () => {
    calls += 1;
    if (calls === 1) {
      return new Response('slow down', { status: 429, headers: { 'retry-after': '0' } });
    }
    return new Response('ok', { status: 200 });
  };
  const events = [];
  const f = mod.createThrottledFetch({
    baseFetch: fakeFetch,
    throttle: { ...mod.DEFAULT_THROTTLE_CONFIG, maxRequestsPerMinute: 1000, burstCapacity: 1000 },
    onEvent: (e) => events.push(e),
  });
  const resp = await f('https://example.test/v1/chat/completions', { method: 'POST' });
  assert.strictEqual(resp.status, 200);
  assert.strictEqual(calls, 2, '应重试一次');
  assert.ok(events.some((e) => e.type === 'rate_limited_retry'), '应上报 rate_limited_retry');
});

// ── 6) GET 不受限流 ──────────────────────────────────────────────────
check('fetch 包装器：GET 直通不占配额', async () => {
  let calls = 0;
  const fakeFetch = async () => { calls += 1; return new Response('ok', { status: 200 }); };
  const f = mod.createThrottledFetch({
    baseFetch: fakeFetch,
    throttle: { ...mod.DEFAULT_THROTTLE_CONFIG, maxRequestsPerMinute: 1, burstCapacity: 1 },
  });
  await f('https://example.test/v1/models', { method: 'GET' });
  await f('https://example.test/v1/models', { method: 'GET' });
  assert.strictEqual(calls, 2);
});

// ── 7) POST 受速率闸约束（10/min ⇒ 第 11 个被排队） ──────────────────
check('fetch 包装器：POST 超过速率上限时进入队列（不丢请求）', async () => {
  let now = Date.now();
  const seen = [];
  const fakeFetch = async () => { seen.push(now); return new Response('ok', { status: 200 }); };
  const f = mod.createThrottledFetch({
    baseFetch: fakeFetch,
    throttle: { ...mod.DEFAULT_THROTTLE_CONFIG, maxRequestsPerMinute: 10, burstCapacity: 10, maxConcurrent: 10 },
    now: () => now,
  });
  const ps = [];
  for (let i = 0; i < 12; i++) {
    ps.push(f('https://example.test/v1/chat/completions', { method: 'POST' }));
  }
  await Promise.race([Promise.all(ps), new Promise((r) => setTimeout(r, 200))]);
  assert.strictEqual(seen.length, 10, '放行数应等于桶容量，实际 ' + seen.length);
});

(async () => {
  let failed = 0;
  for (const [name, fn] of checks) {
    try {
      await fn();
      console.log('   PASS: ' + name);
    } catch (e) {
      failed += 1;
      console.log('   FAIL: ' + name + ' :: ' + e.message);
    }
  }
  console.log(`== 断言 ${checks.length - failed}/${checks.length} 通过`);
  process.exit(failed === 0 ? 0 : 1);
})();
JSEOF

node "${WORK}/behavior.test.cjs" "${WORK}/out"
echo "== 全部通过 ✅"

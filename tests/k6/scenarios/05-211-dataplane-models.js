// 211 dual-node 认证数据面基线（GET /v1/models，零上游调用）。
//
// 目的：隔离上游 LLM 延迟/限流，量化 nginx least_conn -> 8781(active)+8784(traffic-only)
// 两副本在真实鉴权路径（sk-* key -> KeyVerifier 内存 key store）上的吞吐与延迟上限。
// 与 04-211-dual-baseline.js（无鉴权健康面）互补；chat completions 混合负载基线见
// k6-scripts/mixed-load-test.js。
//
// 运行（在 211 本机，经 nginx 域名/443）：
//   API_KEY="$(cat /root/.gw-k6-test.key)" \
//   k6 run --summary-export=/tmp/k6-dataplane-models-summary.json \
//     tests/k6/scenarios/05-211-dataplane-models.js
import http from 'k6/http';
import { check } from 'k6';
import { Rate } from 'k6/metrics';

const BASE = __ENV.BASE_URL || 'https://llm.itestu.cn';
const API_KEY = __ENV.API_KEY || 'test-key-placeholder';
const UA = __ENV.K6_UA || 'k6-211-dataplane-models/2026-12-18';

const errors = new Rate('baseline_errors');

export const options = {
  discardResponseBodies: true,
  scenarios: {
    authed_models_ramp: {
      executor: 'ramping-arrival-rate',
      startRate: 20,
      timeUnit: '1s',
      preAllocatedVUs: 50,
      maxVUs: 200,
      stages: [
        { target: 20, duration: '5s' },
        { target: 50, duration: '10s' },
        { target: 50, duration: '15s' },
        { target: 100, duration: '10s' },
        { target: 100, duration: '15s' },
        { target: 200, duration: '10s' },
        { target: 200, duration: '15s' },
        { target: 400, duration: '10s' },
        { target: 400, duration: '15s' },
        { target: 0, duration: '5s' },
      ],
    },
  },
  thresholds: {
    http_req_failed: ['rate<0.01'],
    http_req_duration: ['p(95)<200', 'p(99)<500'],
    baseline_errors: ['rate<0.01'],
  },
};

export default function () {
  const res = http.get(`${BASE}/v1/models`, {
    headers: {
      'Authorization': `Bearer ${API_KEY}`,
      'User-Agent': UA,
    },
    timeout: '5s',
    tags: { endpoint: '/v1/models' },
  });
  const ok = check(res, {
    'status 200': (r) => r.status === 200,
  });
  errors.add(!ok);
}

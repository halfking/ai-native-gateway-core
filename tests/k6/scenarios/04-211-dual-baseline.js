// 211 dual-node baseline (least_conn) — zero-side-effect health endpoints.
// Routes through nginx `ns_llm_gateway_upstream` -> 8781 (active) + 8784 (traffic-only).
// Run on 211:  k6 run --summary-export=/tmp/k6-211-summary.json /tmp/k6-211-dual-baseline.js
import http from 'k6/http';
import { check } from 'k6';
import { Rate } from 'k6/metrics';

const BASE = __ENV.BASE_URL || 'http://100.106.67.198:8000';
const HOST = __ENV.HOST_HEADER || 'llm.itestu.cn';
const UA = __ENV.K6_UA || 'k6-211-dual-baseline/2026-12-17';

const errors = new Rate('baseline_errors');

export const options = {
  discardResponseBodies: true,
  scenarios: {
    healthz_readyz_ramp: {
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
  const path = (__ITER % 2) === 0 ? '/readyz' : '/healthz';
  const res = http.get(`${BASE}${path}`, {
    headers: { Host: HOST, 'User-Agent': UA },
    timeout: '5s',
    tags: { endpoint: path },
  });
  const ok = check(res, {
    'status 200': (r) => r.status === 200,
  });
  errors.add(!ok);
}

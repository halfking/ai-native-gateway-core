# Credential selfcheck batch rotation and status persistence

## Problem

`CredentialSelfcheckWorker` woke every five minutes but selected one due
credential with `LIMIT 1`. With 109 active credentials that made one full
rotation take about nine hours. The worker also recorded only
`self_check_runs` and `system_probe_runs`, so the `credentials` health and
probe fields stayed stale even after a selfcheck completed.

## Behavior after the fix

- Each cycle selects up to 16 due credentials using the existing
  least-recently-checked ordering. The 16-credential size is a nominal
  healthy-path budget. Long upstream timeouts or fallback ladders can make a
  cycle longer, so the ticker does not promise a hard one-hour fleet bound.
- Each cycle scans up to four times the batch size in least-recently-checked
  order. This gives the worker candidates beyond rows currently claimed by a
  different instance. Each candidate is then rechecked and processed
  sequentially under the existing PostgreSQL advisory lock. A lock held by
  another worker is skipped, so two instances cannot probe the same credential
  at once.
- A completed selfcheck updates the credential health/probe surface through a
  dedicated `writeCredentialSelfcheckStatus` CTE helper that uses the shared
  probe status-write metrics.
  - Success records `health_status=healthy`, clears `health_error`, resets
    `probe_consecutive_failures`, and marks `last_probe_success=true`.
	- Credential-scoped authentication and network failures record
	  `health_status=unreachable`. Provider 5xx/upstream-down, rate-limit, quota,
	  model, and malformed-response failures are observation only. They
	  update `last_probe_at`, `last_probe_success=false`, and the backoff counter
	  while leaving the health verdict, error detail, freshness timestamp, source,
	  latency, and model untouched. This prevents a failed probe model from
	  removing every binding from routing or making periodic quota recovery treat
	  an inconclusive round as a fresh successful health check.
	- Credential-evidence outcomes refresh `health_checked_at`,
	  `health_source=probe`, `health_probe_model`, `health_latency_ms`, and
	  `last_probe_at`. A successful round clears the bounded error detail. A
	  credential-scoped failure retains its bounded error detail, increments
	  `probe_consecutive_failures`, and marks `last_probe_success=false`.
- Selfcheck does not assign `availability_state`, `quota_state`, reason
  ownership, or `state_updated_at`. Those fields remain under the existing
  routing, quota, and operator writers. A newer state or health update or a
  protected credential causes the health fields to remain unchanged while
  probe bookkeeping still records the fresh selfcheck when its cadence row is
  due. The status write locks the credential row while it evaluates
  `health_checked_at`, so a newer health verdict cannot race that decision.
  `state_updated_at` remains under the existing state writers and is not used
  as this guard because the selfcheck's own routing write-through advances it
  before the selfcheck bookkeeping statement runs.
  A protected credential produces a visible zero-row write result. Credential-
  scoped health transitions invalidate the candidate cache through the same
  hooks used by the other probe workers. An unreachable result uses the
  demotion-aware hook only when that health verdict won the optimistic race, so
  stale reserve plans cannot serve a newly removed credential and a newer
  external verdict is not displaced.
- A loopback timeout, transport failure, rejected selfcheck API key, or
  recognized local gateway routing/executor failure is gateway-only evidence.
  It is persisted in `self_check_runs` using the existing canonical `internal`
  error type when needed, stops the remaining fallback candidates and the
  current batch, and leaves the credential health and quota-probe freshness
  fields untouched. This prevents a gateway outage, stale worker key, or
  gateway admission throttle from making every credential look freshly checked
  and recoverable.
- If the shared selfcheck key receives a gateway-scoped rate limit, the current
  batch stops after that credential. The next cycle applies the existing
  primary-only cooldown behavior.

## Verification

The regression suite covers the batch limit and order, health-state mapping,
successful and failed credential status writes, and the existing selfcheck
rate-limit behavior. Run the focused package suite with

```bash
go test ./bg -count=1
```

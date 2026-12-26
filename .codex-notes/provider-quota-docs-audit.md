# Checkpoint provider quota docs audit

## Goal
Parent requested official-source audit for OpenRouter, Groq, and Google AI Studio free quota integration, including free-model identifiers, quota headers/APIs, 429 retry behavior, and implementation guidance. No repository code changed.

## Research completed
- OpenRouter official free-model collection: https://openrouter.ai/collections/free-models. Free variants end in `:free`, are $0, share account-level free cap 20 RPM + 50 RPD, rising to 1000 RPD after $10 credits. Failed attempts count toward daily cap. `openrouter/free` auto-selects a free model. One API key works across models.
- OpenRouter FAQ: https://openrouter.ai/docs/faq. `:free` is a catalog variant, free-model limits depend on purchased credits, `/api/v1/models` available, provider fallback is automatic, credits API gives live account balance/remaining credits. This is account credit data, not a per-model free-token remaining endpoint.
- OpenRouter failure guidance: https://learn.openrouter.ai/courses/first-request/when-a-request-fails. 429 can originate from OpenRouter or upstream provider. Honor `Retry-After` when present. If absent, use increasing backoff and cap retries. 503 can also be temporary and honor Retry-After. 402 is credits/budget, not a retryable free quota signal by default.
- Groq official rate-limit docs: https://console.groq.com/docs/rate-limits. Response headers always include `x-ratelimit-limit-requests` (RPD), `x-ratelimit-limit-tokens` (TPM), `x-ratelimit-remaining-requests`, `x-ratelimit-remaining-tokens`, `x-ratelimit-reset-requests`, `x-ratelimit-reset-tokens`. `retry-after` is only present on a 429. Limits are organization-level, not per end-user. Docs list RPM/RPD/TPM/TPD and separate ITPM/OTPM where configured.
- Google official docs search did not expose a supported public REST endpoint returning remaining AI Studio free quota. Google Gemini API quota is project/model rate-limits viewed in AI Studio rate-limit/usage UI and Cloud quota pages. A Google forum official staff post says 429 may be RPM/TPM/RPD, spend cap, or tier drop, and recommends long backoff. Existing local code's Google fetcher should remain fail-open/no-op rather than inventing remaining quota.

## Key design recommendations
1. OpenRouter free detection should use model IDs ending `:free` and optionally `openrouter/free`; do not treat arbitrary $0 paid/provider entries as the same quota pool. Keep account-level free cap separate from provider-specific upstream 429s.
2. Groq is the strongest direct signal source. Parse all x-ratelimit headers into a primary RPD request window plus evidence windows for TPM and reset durations. Treat organization-level headers as shared pool evidence. Parse composite reset durations.
3. For any provider 429, prefer Retry-After, then reset header, then bounded exponential backoff with jitter. Persist cooldown per credential/provider/model where evidence is scoped. Do not multiply retries across router layers.
4. Google AI Studio should be modeled as fail-open with no authoritative remaining-quota fetcher. Use response 429/RESOURCE_EXHAUSTED and body RetryInfo/QuotaFailure where available to set cooldown. Do not claim continuous free token acquisition from a nonexistent remaining-quota API.
5. Dynamic routing should score only healthy, non-cooled credentials with positive quota evidence, and retain unknown quota as eligible but lower confidence. Queue writes are asynchronous in OmniFree-like designs, so stale preflight and dropped quota writes need tests/metrics.

Task /root/external_provider_research: research official OpenRouter, Groq, Google AI Studio quotas/rate limits/headers/usage endpoints and Go adaptation. No repository changes.

Findings sent to parent /root via collaboration.send_message. Key sources:
- OpenRouter limits https://openrouter.ai/docs/api_reference/limits. /api/v1/key ordinary key returns free_model_daily_requests used/limit/remaining, key cap/budgets. /api/v1/credits requires management/admin key. Free :free 20 RPM, 50/day <10 credits, 1000/day >=10, failures count. 429 X-RateLimit headers, Retry-After conditions, success no headers, upstream provider_code body metadata.
- OpenRouter free models https://openrouter.ai/collections/free-models. Free variants 20 RPM, 50/day or 1000/day after >=$10, shared account pool.
- OpenRouter credits https://openrouter.ai/docs/api/api-reference/credits/get-remaining-credits.
- Groq limits https://console.groq.com/docs/rate-limits. Current free rows parsed from official page. Headers always x-ratelimit-limit/remaining requests/tokens, reset values durations (e.g. 2m59.56s, 7.66s); retry-after only on 429. Limits org-level, project can lower; no public usage/quota endpoint.
- Groq projects https://console.groq.com/docs/projects; Billing FAQ https://console.groq.com/docs/billing-faqs.
- Google AI Studio rate limits https://ai.google.dev/gemini-api/docs/rate-limits redirects aistudio docs. RPM/TPM/RPD per project, RPD midnight Pacific, model-specific, exact active limits dashboard. No universal current text Gemini free table. Examples current page Live1 5/65k/20, Transcribe 30/100k/300, Decision 200/50k/10k.
- Google API errors https://ai.google.dev/gemini-api/docs/api-errors; troubleshooting https://ai.google.dev/gemini-api/docs/troubleshooting. 429 classes, RetryInfo details may contain retryDelay; no guarantee Retry-After headers.
- Google quota API https://docs.cloud.google.com/service-usage/docs/reference/rest/v1beta1/services.consumerQuotaMetrics/list. Cloud quota definitions only, Monitoring for usage. AI Studio quotas separate per https://docs.cloud.google.com/docs/quotas/view-manage.

Need if context resets: parent already has full summary via message. No code changes. Unified strategy: OpenRouter poll /key 45s + local 20 RPM limiter, Groq parse response headers and shared org/project cooldown, Google parse RPC QuotaFailure/RetryInfo body and project-level shared cooldown, no fake quota polling. Existing QuotaTracker parseRetryAfterRelative only handles single integer units, Groq composite decimal durations need extension if implemented.

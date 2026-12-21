package quotafetcher

import "context"

// googleAIStudioFetcher documents the intentional boundary for Gemini
// Developer API quota discovery. Google AI Studio does not expose a supported
// remaining-quota REST endpoint for ordinary API keys, so proactive polling
// would either be misleading or require a dashboard-only credential. The
// existing OmniFree 429 correction path persists RetryInfo/QuotaFailure body
// evidence instead. Returning nil keeps routing fail-open until that evidence
// is available.
type googleAIStudioFetcher struct{}

func (googleAIStudioFetcher) Fetch(context.Context, FetchRequest) (*QuotaInfo, error) {
	return nil, nil
}

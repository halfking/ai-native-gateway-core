package pending

import (
	"context"

	"github.com/redis/go-redis/v9"
)

var recordRoutedModelScript = redis.NewScript(`
if redis.call('HGET', KEYS[1], 'status') == 'completed'
    and redis.call('HGET', KEYS[1], 'tenant_id') == ARGV[1] then
    return redis.call('HSET', KEYS[1], 'routed_model', ARGV[2])
end
return 0
`)

// RecordRoutedModel annotates an existing completed replay after the gateway
// accepts the result. A missing, expired, or failed entry stays untouched.
func (s *Store) RecordRoutedModel(ctx context.Context, tenantID, sessionID, requestID, model string) error {
	if !s.Enabled() || tenantID == "" || sessionID == "" || requestID == "" || model == "" {
		return nil
	}
	return recordRoutedModelScript.Run(ctx, s.rdb, []string{entryKey(sessionID, requestID)}, tenantID, model).Err()
}

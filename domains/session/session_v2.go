package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func generateGwSessionID() string {
	return "gw_" + uuid.New().String()
}

func (sm *Manager) CreateV2(ctx context.Context, apiKeyID int, tenantID, deviceSeed, taskID string) (*Session, error) {
	// 2026-09-08 audit: same defensive contract as EnsureV2WithID/BindAPIKey —
	// nil-check the redis client at entry so a future caller wiring the
	// manager without redis panics here as an error, not in a goroutine.
	if sm == nil || sm.redis == nil || sm.redis.client == nil {
		return nil, fmt.Errorf("session: create requires redis client")
	}
	if taskID == "" {
		taskID = "default"
	}

	sessionID := generateGwSessionID()
	sessionKey := generateSessionKey(apiKeyID, tenantID)

	now := time.Now()
	session := &Session{
		SessionID:  sessionID,
		SessionKey: sessionKey,
		APIKeyID:   apiKeyID,
		TenantID:   tenantID,
		TaskID:     taskID,
		Namespace:  "gw",
		Devices: []Device{
			{DeviceSeed: deviceSeed, FirstSeen: now, LastSeen: now},
		},
		CreatedAt:  now,
		LastActive: now,
		ExpiresAt:  now.Add(sm.ttl),
	}

	devicesJSON, _ := json.Marshal(session.Devices)
	cacheInfoJSON, _ := json.Marshal(session.ProviderCache)

	sessionKeyRedis := "session:key:" + sessionKey
	activeKeyRedis := fmt.Sprintf("session:apiKey:%d:active", apiKeyID)

	pipe := sm.redis.client.Pipeline()
	pipe.HSet(ctx, "session:"+sessionID, map[string]any{
		"api_key_id":          strconv.Itoa(apiKeyID),
		"tenant_id":           tenantID,
		"session_key":         sessionKey,
		"task_id":             taskID,
		"namespace":           "gw",
		"created_at":          now.Format(time.RFC3339),
		"last_active":         now.Format(time.RFC3339),
		"expires_at":          session.ExpiresAt.Format(time.RFC3339),
		"devices":             string(devicesJSON),
		"provider_cache_info": string(cacheInfoJSON),
	})
	// 2026-08-18: this Expire was missing, so every v2 session hash was
	// persistent. Sessions with no follow-up state write (the majority —
	// last_active == created_at) never hit the TTL re-arm done by
	// SetTitle/UpdateState/etc., accumulating ~90k dead keys in the shared
	// session Redis. The session:key index below DID expire, orphaning the
	// main hash forever.
	pipe.Expire(ctx, "session:"+sessionID, sm.ttl)
	pipe.Set(ctx, sessionKeyRedis, sessionID, sm.ttl)
	pipe.SAdd(ctx, activeKeyRedis, sessionID)
	pipe.Expire(ctx, activeKeyRedis, sm.ttl)
	_, err := pipe.Exec(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create session v2 in redis: %w", err)
	}

	return session, nil
}

// EnsureV2WithID registers a session record for a caller-supplied session id
// (e.g. a gw_ id honored verbatim from X-Gw-Session-Id). It is idempotent:
// when the id already resolves, the existing record is returned untouched
// (created=false). Without this registration a client that reuses the same
// id across a conversation hits ErrSessionNotFound on EVERY request — the
// session never becomes resolvable, so Touch/session-scoped state can never
// engage and turns cannot accumulate coherently.
//
// 2026-11-29: a record that outlived its own expires_at is RECLAIMED. Touch
// re-arms the key TTL on every request, but expires_at is written once at
// creation — so a conversation resumed after TTL-since-its-first-request yet
// within TTL of its last request arrives with a hash that Get reports as
// ErrSessionExpired while the key still exists. The caller already treats
// expired as absent (r1029) and asks to register; the old script saw "key
// exists", refused, the re-read below returned expired again, and the request
// died with 503 "session store unavailable" on EVERY retry until the key TTL
// ran out (211: a ZCode conversation resumed three days later — 10 failed
// requests, the conversation unusable for as long as the stale key lived).
// Expired ≈ NotFound: the id is re-registered under the same id.
func (sm *Manager) EnsureV2WithID(ctx context.Context, sessionID string, apiKeyID int, tenantID, deviceSeed, taskID string) (*Session, bool, error) {
	// 2026-09-07 audit: mirror BindAPIKey's guard — the caller invokes this
	// from a goroutine, and a nil redis client panicking there would take
	// down the whole process, not just this registration.
	if sm == nil || sm.redis == nil || sm.redis.client == nil || sessionID == "" || apiKeyID <= 0 {
		return nil, false, fmt.Errorf("session: ensure requires redis client, session id and api key")
	}
	existing, getErr := sm.Get(ctx, sessionID)
	if getErr == nil && existing != nil {
		return existing, false, nil
	}
	// staleExpiresAt is the compare-and-swap guard carried into the script:
	//   ""             the id is absent (NotFound, or a store fault the
	//                  script's EXISTS check will arbitrate) — plain create;
	//   a timestamp    Get saw a logically expired record carrying it;
	//   expiresAtMissing  an expired record whose expires_at field is gone.
	// A live record — or one changed since it was read — keeps its owner.
	staleExpiresAt := ""
	if errors.Is(getErr, ErrSessionExpired) {
		cur, herr := sm.redis.client.HGet(ctx, "session:"+sessionID, "expires_at").Result()
		switch {
		case herr == nil:
			// Only a value that is itself in the past proves the record the
			// caller read is the dead one. Get and this read are two steps:
			// another claimant may have re-registered the id in between, and
			// its fresh (future) timestamp must never be carried as "stale"
			// — that would let the second claimant overwrite the winner.
			if t, perr := parseTime(cur); perr == nil && t.Before(time.Now()) {
				staleExpiresAt = cur
			}
		case errors.Is(herr, redis.Nil):
			// No such field: either the key vanished (absent) or the record
			// is malformed (a hash without expires_at reads as expired).
			exists, eerr := sm.redis.client.Exists(ctx, "session:"+sessionID).Result()
			if eerr != nil {
				return nil, false, fmt.Errorf("failed to ensure session v2 in redis: %w", eerr)
			}
			if exists == 1 {
				staleExpiresAt = expiresAtMissing
			}
		default:
			return nil, false, fmt.Errorf("failed to ensure session v2 in redis: %w", herr)
		}
	}
	if taskID == "" {
		taskID = "default"
	}

	sessionKey := generateSessionKey(apiKeyID, tenantID)
	now := time.Now()
	session := &Session{
		SessionID:  sessionID,
		SessionKey: sessionKey,
		APIKeyID:   apiKeyID,
		TenantID:   tenantID,
		TaskID:     taskID,
		Namespace:  "gw",
		Devices: []Device{
			{DeviceSeed: deviceSeed, FirstSeen: now, LastSeen: now},
		},
		CreatedAt:  now,
		LastActive: now,
		ExpiresAt:  now.Add(sm.ttl),
	}

	devicesJSON, _ := json.Marshal(session.Devices)
	cacheInfoJSON, _ := json.Marshal(session.ProviderCache)

	sessionKeyRedis := "session:key:" + sessionKey
	activeKeyRedis := fmt.Sprintf("session:apiKey:%d:active", apiKeyID)

	// 2026-09-08 audit: the previous pipeline HSet-unconditionally wrote
	// session:<id> between the Get check and the write (check-then-act).
	// Two different api keys concurrently first-using the same legacy id
	// both passed the Get→NotFound gate, and the later pipeline stole the
	// hash — the first key then hit a permanent (TTL-lived) 403 on every
	// follow-up request. The script makes exists-check + write atomic:
	// first writer wins, the loser falls through to the re-Get below and
	// keeps the pre-registration "honored, unresolvable" behavior instead
	// of acquiring someone else's session.
	//
	// ARGV[1] is the caller's observation of the id (see staleExpiresAt):
	// an existing key is replaced only while it still shows that exact
	// stale state — two claimants of one expired id cannot both win, the
	// loser re-reads the winner's fresh record and is adjudicated by the
	// caller. DEL first so no field of the dead record (status, stopped_at,
	// fp slot, current credential…) survives into the re-registered one.
	fields := []any{
		"api_key_id", strconv.Itoa(apiKeyID),
		"tenant_id", tenantID,
		"session_key", sessionKey,
		"task_id", taskID,
		"namespace", "gw",
		"created_at", now.Format(time.RFC3339),
		"last_active", now.Format(time.RFC3339),
		"expires_at", session.ExpiresAt.Format(time.RFC3339),
		"devices", string(devicesJSON),
		"provider_cache_info", string(cacheInfoJSON),
	}
	args := append([]any{staleExpiresAt}, fields...)
	args = append(args, int(sm.ttl/time.Second), sessionID)
	created, err := ensureV2WithIDScript.Run(ctx, sm.redis.client,
		[]string{"session:" + sessionID, sessionKeyRedis, activeKeyRedis}, args...).Int()
	if err != nil {
		return nil, false, fmt.Errorf("failed to ensure session v2 in redis: %w", err)
	}
	if created == 0 {
		// Race lost: the id is (or was just re-)registered concurrently.
		// Re-read so the caller gets the real owner's record (created=false).
		existing, gerr := sm.Get(ctx, sessionID)
		if gerr != nil {
			return nil, false, gerr
		}
		return existing, false, nil
	}

	return session, true, nil
}

// expiresAtMissing stands in for an expired record whose expires_at field is
// absent; a real value is always an RFC3339 timestamp, never this.
const expiresAtMissing = "<missing>"

// ensureV2WithIDScript is the atomic insert-if-absent of EnsureV2WithID.
// KEYS: 1 session:<id>, 2 session:key:<sessionKey>, 3 session:apiKey:<id>:active
// ARGV: 1 staleExpiresAt | 2..n-2 hash fields | n-1 ttl seconds | n session id
var ensureV2WithIDScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
  local cur = redis.call('HGET', KEYS[1], 'expires_at')
  if not cur then cur = '<missing>' end
  if ARGV[1] == '' or cur ~= ARGV[1] then
    return 0
  end
  redis.call('DEL', KEYS[1])
end
redis.call('HSET', KEYS[1], unpack(ARGV, 2, #ARGV - 2))
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[#ARGV - 1]))
redis.call('SET', KEYS[2], ARGV[#ARGV], 'NX', 'EX', tonumber(ARGV[#ARGV - 1]))
redis.call('SADD', KEYS[3], ARGV[#ARGV])
redis.call('EXPIRE', KEYS[3], tonumber(ARGV[#ARGV - 1]))
return 1
`)

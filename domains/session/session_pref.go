package session

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const SessionPreferenceTTL = 7 * 24 * time.Hour

type SessionPrefValue struct {
	CredentialID int    `json:"credential_id"`
	Model        string `json:"model,omitempty"`
}

type SessionPreference struct {
	redis *RedisClient
	ttl   time.Duration
}

func NewSessionPreference(redisClient *RedisClient) *SessionPreference {
	return NewSessionPreferenceWithTTL(redisClient, SessionPreferenceTTL)
}

// NewSessionPreferenceWithTTL creates a preference store with an explicit
// expiry. The default constructor remains the production entry point; this
// compatibility constructor supports callers that need a shorter lifecycle.
func NewSessionPreferenceWithTTL(redisClient *RedisClient, ttl time.Duration) *SessionPreference {
	if ttl <= 0 {
		ttl = SessionPreferenceTTL
	}
	return &SessionPreference{redis: redisClient, ttl: ttl}
}

func (sp *SessionPreference) redisKey(sessionID string) string {
	return fmt.Sprintf("session_pref:%s", sessionID)
}

func (sp *SessionPreference) Get(ctx context.Context, sessionID string) (*SessionPrefValue, bool) {
	if sp == nil || sp.redis == nil {
		return nil, false
	}
	data, err := sp.redis.client.Get(ctx, sp.redisKey(sessionID)).Result()
	if err == redis.Nil || err != nil {
		return nil, false
	}
	var val SessionPrefValue
	if err := json.Unmarshal([]byte(data), &val); err == nil {
		return &val, true
	}
	credID, err := strconv.Atoi(data)
	if err != nil {
		return nil, false
	}
	return &SessionPrefValue{CredentialID: credID}, true
}

func (sp *SessionPreference) GetModel(ctx context.Context, sessionID string) string {
	val, found := sp.Get(ctx, sessionID)
	if !found || val == nil {
		return ""
	}
	return val.Model
}

func (sp *SessionPreference) Set(ctx context.Context, sessionID string, credentialID int, model string) error {
	if sp == nil || sp.redis == nil {
		return nil
	}
	data, err := json.Marshal(SessionPrefValue{CredentialID: credentialID, Model: model})
	if err != nil {
		return fmt.Errorf("json marshal session pref failed: %w", err)
	}
	ttl := sp.ttl
	if ttl <= 0 {
		ttl = SessionPreferenceTTL
	}
	return sp.redis.client.Set(ctx, sp.redisKey(sessionID), data, ttl).Err()
}

func (sp *SessionPreference) Delete(ctx context.Context, sessionID string) error {
	if sp == nil || sp.redis == nil {
		return nil
	}
	return sp.redis.client.Del(ctx, sp.redisKey(sessionID)).Err()
}

func (sp *SessionPreference) ClearOnModelSwitch(ctx context.Context, sessionID string, oldModel, newModel string) error {
	return sp.Delete(ctx, sessionID)
}

// RouteDegradeTTL 是「模型级降级记忆」的存活时长。
//
// 2026-12-22（L461／第 330 轮「路由记忆与回切」轮新增）：模型级降级
// （原模型不可用 ⇒ 临时改投备选模型）必须被**记住**，否则每次请求都会
// 重新踩同一个坏模型；记忆过期后回到常规 auto 选路。
//
// 2 小时：覆盖「上游模型临时下线 / 配额窗口重置」的典型等待窗口；又远短于
// SessionPreferenceTTL（7 天），不会把会话长期钉在降级模型上。
const RouteDegradeTTL = 2 * time.Hour

// RouteDegrade 记录一次「模型级降级」：原模型不可用 ⇒ 本会话临时改投
// FallbackModel。原模型恢复后（由调用方判定）可以自动切回。
type RouteDegrade struct {
	// OriginModel 是降级前的原模型（用户/auto 路由最初选中的模型）。
	//
	// 字段名刻意**不叫** OriginalModel：domains/streaming 有一条 AST 门
	// （auto_model_failover_state_access_guard_test.go）按**字段名**禁止
	// 直读 ModelFailoverState 的导出字段（OriginalModel / CurrentModel /
	// CheckCount …），任何同名 selector 都会被判红 —— 即便类型无关。
	OriginModel string `json:"original_model"`
	// FallbackModel 是本次实际改投的模型。
	FallbackModel string `json:"fallback_model,omitempty"`
	// Reason 是降级原因（尽力而为的人类可读串）。
	Reason string `json:"reason,omitempty"`
	// At 是降级发生时刻。
	At time.Time `json:"at"`
}

// degradeKey 返回模型级降级记忆的 Redis 键。
//
// 与 session_pref:{sid} **分开**：session_pref 的写入路径（每次成功都会
// 覆盖 {credential_id, model}）不得顺手抹掉降级记忆 ⇒ 两者必须各自独立。
func (sp *SessionPreference) degradeKey(sessionID string) string {
	return fmt.Sprintf("session_route_degraded:%s", sessionID)
}

// MarkDegraded 记录一次模型级降级（同一会话重复降级覆盖同一条记录）。
//
// 2026-12-22（L461）：这是「路由记忆请求最初的模型」的**模型级**落点。
// 与节点级记忆（executors/sticky.go 的降级标记）并列：
//
//	· 节点级：记住**最初的凭据**（同模型内换节点）；
//	· 模型级：记住**最初的模型**（跨模型降级后切回）。
//
// ★★ 二次降级不得覆盖「原模型」（L461 补记 · 顾问复审发现）★★：
//
//	降级链可以是 A → B → C（每次都是「当前模型没有可用节点」）。
//
// 若每次都把 origin 覆盖成上一次降级落点，origin 就变成了 B ⇒
// 「记住**最初**的模型」失效（A 恢复后回不去，只记得 B）。
// ⇒ 已存在记录时：**保留既有 origin**，只更新「这次降级到了哪个模型」。
//
//	诚实边界：这里是 GET + SET 两步，**不是原子事务** ⇒ 同一会话的两次
//	并发首降级（几乎不可能：需要同一会话在同瞬间出现两个不同的首个
//	降级模型）可能让 origin 在两个模型之间摇摆；摇摆的结果仍是一个
//	**曾经降级过**的模型，回切语义不丢。
func (sp *SessionPreference) MarkDegraded(
	ctx context.Context,
	sessionID string,
	originalModel string,
	fallbackModel string,
	reason string,
) error {
	if sp == nil || sp.redis == nil || sessionID == "" || originalModel == "" {
		return nil
	}
	origin := originalModel
	if existing, ok := sp.GetDegraded(ctx, sessionID); ok && existing.OriginModel != "" {
		origin = existing.OriginModel
	}
	data, err := json.Marshal(RouteDegrade{
		OriginModel:   origin,
		FallbackModel: fallbackModel,
		Reason:        reason,
		At:            time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("json marshal route degrade failed: %w", err)
	}
	return sp.redis.client.Set(ctx, sp.degradeKey(sessionID), data, RouteDegradeTTL).Err()
}

// GetDegraded 读取会话的模型级降级记忆。
func (sp *SessionPreference) GetDegraded(ctx context.Context, sessionID string) (*RouteDegrade, bool) {
	if sp == nil || sp.redis == nil || sessionID == "" {
		return nil, false
	}
	data, err := sp.redis.client.Get(ctx, sp.degradeKey(sessionID)).Result()
	if err != nil || data == "" {
		return nil, false
	}
	var out RouteDegrade
	if err := json.Unmarshal([]byte(data), &out); err != nil {
		return nil, false
	}
	if out.OriginModel == "" {
		return nil, false
	}
	return &out, true
}

// ClearDegraded 清除模型级降级记忆（原模型已恢复并切回时调用）。
func (sp *SessionPreference) ClearDegraded(ctx context.Context, sessionID string) error {
	if sp == nil || sp.redis == nil || sessionID == "" {
		return nil
	}
	return sp.redis.client.Del(ctx, sp.degradeKey(sessionID)).Err()
}

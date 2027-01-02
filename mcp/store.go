package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// BootstrapRecord 是密钥引导（apply/claim）的辅助状态。
type BootstrapRecord struct {
	Kind string `json:"kind"`
	// Token apply 的幂等键或 claim 的一次性领取令牌。
	Token string `json:"token"`
	// KeyID 关联的凭证 ID。
	KeyID string `json:"key_id,omitempty"`
	// Plaintext 一次性明文（仅 claim 之前保存，领取后清空）。
	Plaintext string `json:"plaintext,omitempty"`
	// ClaimTokenHash binds the one-time claim to the token returned by Apply.
	ClaimTokenHash string   `json:"claim_token_hash,omitempty"`
	KeySpec        *KeySpec `json:"key_spec,omitempty"`
	// Status 状态：pending / approved / claimed / rejected。
	Status string `json:"status"`
	// TenantID / Device / IP 归属信息。
	TenantID string `json:"tenant_id,omitempty"`
	Device   string `json:"device,omitempty"`
	IP       string `json:"ip,omitempty"`
	// Bindings 领取时下发的后端地址。
	Bindings  map[string]string `json:"bindings,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// AdapterArchive 是适配器的归档墓碑（2027-W01 R3 软删/生命周期）。
//
// ★ 独立于 Adapter 本体存储（不是 Adapter 的字段）：归档是生命周期状态，
// 不进入数据面的适配器快照；旧 store 文件没有该 map 时由 ensureMaps 兜底为空表。
type AdapterArchive struct {
	ArchivedAt time.Time `json:"archived_at"`
}

// AdapterEntry 是适配器及其归档状态。控制面/同步器需要区分「不存在」与
// 「已归档」时使用；数据面 ListAdapters/GetAdapter 默认跳过已归档条目。
type AdapterEntry struct {
	Adapter    Adapter
	Archived   bool
	ArchivedAt time.Time
}

// Store 是网关注册面（控制面）的持久化抽象。
//
// 默认实现是内存实现（NewMemoryStore）；需要落盘时用 NewFileStore。
// 之所以不直接落在 Postgres：注册面是低频写、高频读的小数据集，且网关需要
// 能作为「独立部署」的轻量进程运行（不牵动数据库迁移链）。
type Store interface {
	// ListAdapters 列出适配器（租户内 + 共享）；已归档条目默认排除。
	ListAdapters(ctx context.Context, tenantID string) ([]Adapter, error)
	// GetAdapter 按名取适配器；租户优先，回退共享；已归档条目视同不存在
	// （跳过租户自有键回退共享，与硬删后的解析口径一致）。
	GetAdapter(ctx context.Context, tenantID, name string) (*Adapter, error)
	// PutAdapter 新增或更新适配器；已归档键位返回 ErrConflict（先恢复或硬删）。
	PutAdapter(ctx context.Context, a Adapter) error
	// DeleteAdapter 删除适配器（同时清归档墓碑与探测快照/历史）。
	DeleteAdapter(ctx context.Context, tenantID, name string) error
	// ListAdapterEntries 列出适配器及其归档状态（租户内 + 共享）；
	// includeArchived=false 时跳过已归档条目（与 ListAdapters 同口径）。
	ListAdapterEntries(ctx context.Context, tenantID string, includeArchived bool) ([]AdapterEntry, error)
	// GetAdapterEntry 按名取适配器及其归档状态；租户优先，回退共享。
	// 返回 (nil, nil) 表示不存在；includeArchived=false 时已归档条目视同不存在。
	GetAdapterEntry(ctx context.Context, tenantID, name string, includeArchived bool) (*AdapterEntry, error)
	// ArchiveAdapter 写归档墓碑（数据本体保留）。不存在返回 ErrNotFound；
	// 已归档返回 (false, nil)（幂等）；managed 连接返回 ErrConflict。
	// 同时清理该键位的主动探测快照与历史（与 DeleteAdapter 的清理集对齐）。
	ArchiveAdapter(ctx context.Context, tenantID, name string) (bool, error)
	// RestoreAdapter 清除归档墓碑。不存在返回 ErrNotFound；未归档返回 (false, nil)。
	RestoreAdapter(ctx context.Context, tenantID, name string) (bool, error)
	// ClearAdapterProbeState 清除某键位的主动探测快照与历史。
	ClearAdapterProbeState(ctx context.Context, tenantID, name string) error
	// PutAdapterProbeState 保存适配器最近一次主动探测快照（覆盖旧值）。
	PutAdapterProbeState(ctx context.Context, tenantID, name string, st AdapterProbeState) error
	// GetAdapterProbeStates 返回该租户范围内全部适配器的最近主动探测快照（按适配器名索引）。
	GetAdapterProbeStates(ctx context.Context, tenantID string) (map[string]AdapterProbeState, error)
	// GetAdapterProbeHistory 返回适配器最近的主动探测记录（旧→新，最多保留 maxAdapterProbeHistory 条）。
	GetAdapterProbeHistory(ctx context.Context, tenantID, name string) ([]AdapterProbeState, error)

	// ListTools 列出工具（租户内 + 共享）。
	ListTools(ctx context.Context, tenantID string) ([]Tool, error)
	// GetTool 按名取工具（租户优先，回退共享）。
	GetTool(ctx context.Context, tenantID, name string) (*Tool, error)
	// GetToolAnyTenant 按名跨租户查找工具（用于判定「该名已被别的租户私有化」）。
	GetToolAnyTenant(ctx context.Context, name string) (*Tool, error)
	// PutTool 新增或更新工具。
	PutTool(ctx context.Context, t Tool) error
	// DeleteTool 删除工具。
	DeleteTool(ctx context.Context, tenantID, name string) error

	// GetKeyByHash 按明文哈希取凭证。
	GetKeyByHash(ctx context.Context, tenantID, hash string) (*Key, error)
	// GetKey 按 ID 取凭证。
	GetKey(ctx context.Context, tenantID, id string) (*Key, error)
	// ListKeys 列出凭证。
	ListKeys(ctx context.Context, tenantID string) ([]Key, error)
	// PutKey 新增或更新凭证。
	PutKey(ctx context.Context, k Key) error
	// TouchKey updates usage without overwriting concurrent credential changes.
	TouchKey(ctx context.Context, tenantID, id string, at time.Time) error

	// ListAgents 列出智能体。
	ListAgents(ctx context.Context, tenantID string) ([]Agent, error)
	// GetAgent 按 ID 取智能体。
	GetAgent(ctx context.Context, tenantID, id string) (*Agent, error)
	// PutAgent 新增或更新智能体。
	PutAgent(ctx context.Context, a Agent) error
	// DeleteAgent 删除智能体。
	DeleteAgent(ctx context.Context, tenantID, id string) error

	// ListSkills 列出技能。
	ListSkills(ctx context.Context, tenantID string) ([]Skill, error)
	// GetSkill 按 ID 取技能。
	GetSkill(ctx context.Context, tenantID, id string) (*Skill, error)
	// PutSkill 新增或更新技能。
	PutSkill(ctx context.Context, s Skill) error
	// DeleteSkill 删除技能。
	DeleteSkill(ctx context.Context, tenantID, id string) error

	// GetApproval 按 ID 取审批。
	GetApproval(ctx context.Context, id string) (*Approval, error)
	// PutApproval 新增或更新审批。
	PutApproval(ctx context.Context, a Approval) error
	// DecideApproval **原子地**裁决一条待审审批。
	//
	// ★ 2026-12-26（第五轮批判式审计轮 R5-9）★：为什么需要这个方法。
	//
	//	「读 ⇒ 判状态 ⇒ 写」这三步在 `PutApproval` 之前是**分离**的
	//	⇒ 两个并发裁决都能读到 `pending` ⇒ 都能通过状态检查
	//	⇒ 都能写成功 ⇒ **同一条审批被裁决两次**
	//	⇒ 且每次都落一条 `approval_approved` 审计事件
	//	⇒ ⇒ 「谁批了什么」的链条被**重复**（实测 PROBE-R5-AC：
	//	30 轮里 5 轮出现 >1 次成功裁决；`-race` 下更甚）。
	//
	//	★ 口径：判据与裁决**必须**在**同一个临界区**里完成
	//	  ⇒ 只有 `pending` 会被裁决 ⇒ 第二次拿到的是**已裁决**的状态
	//	  ⇒ 第二次必须**失败**。
	//
	//	返回语义：
	//	· (nil, nil)      ⇒ 裁决成功，*out 是裁决后的审批。
	//	· (ErrConflict, nil) ⇒ 审批**不存在**或**已不是 pending**（不可裁决）。
	//	· (nil, err)      ⇒ 存储层错误。
	DecideApproval(ctx context.Context, id string, mutate func(*Approval) error) (*Approval, error)
	// ListApprovals 列出审批。
	ListApprovals(ctx context.Context, tenantID string) ([]Approval, error)

	// PutBootstrap 写入引导状态。
	PutBootstrap(ctx context.Context, rec BootstrapRecord) error
	// GetBootstrap 读取引导状态。
	GetBootstrap(ctx context.Context, kind, token string) (*BootstrapRecord, error)
	// ClaimBootstrap validates the claim token and consumes plaintext atomically.
	ClaimBootstrap(ctx context.Context, requestID, tokenHash string, at time.Time) (*BootstrapRecord, error)
	// DeleteBootstrap 删除引导状态。
	DeleteBootstrap(ctx context.Context, kind, token string) error
}

// ---------------------------------------------------------------------------
// 内存实现
// ---------------------------------------------------------------------------

type memoryStore struct {
	mu sync.RWMutex

	managed      managedItems
	adapters     map[string]Adapter
	archived     map[string]AdapterArchive
	tools        map[string]Tool
	keys         map[string]Key // id → key
	keyHash      map[string]string
	agents       map[string]Agent
	skills       map[string]Skill
	approvals    map[string]Approval
	bootstrap    map[string]BootstrapRecord
	probeState   map[string]AdapterProbeState
	probeHistory map[string][]AdapterProbeState
}

// NewMemoryStore 构造内存注册面（默认实现；重启不保留）。
func NewMemoryStore() Store {
	return &memoryStore{
		managed:      managedItems{},
		adapters:     map[string]Adapter{},
		archived:     map[string]AdapterArchive{},
		tools:        map[string]Tool{},
		keys:         map[string]Key{},
		keyHash:      map[string]string{},
		agents:       map[string]Agent{},
		skills:       map[string]Skill{},
		approvals:    map[string]Approval{},
		bootstrap:    map[string]BootstrapRecord{},
		probeState:   map[string]AdapterProbeState{},
		probeHistory: map[string][]AdapterProbeState{},
	}
}

func storeKey(tenantID, name string) string {
	return tenantID + "\x00" + name
}

// visible 判定某租户是否可见该资源。
//
// tenantID 为空表示「不按租户过滤」（管理面/账本视角）；否则可见共享资源
// （owner 为空）与本租户自有资源。
func visible(tenantID, owner string) bool {
	if tenantID == "" {
		return true
	}
	return owner == "" || owner == tenantID
}

func (s *memoryStore) ListAdapters(ctx context.Context, tenantID string) ([]Adapter, error) {
	entries, err := s.ListAdapterEntries(ctx, tenantID, false)
	if err != nil {
		return nil, err
	}
	return adapterEntriesToAdapters(entries), nil
}

func adapterEntriesToAdapters(entries []AdapterEntry) []Adapter {
	out := make([]Adapter, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Adapter)
	}
	return out
}

func (s *memoryStore) ListAdapterEntries(_ context.Context, tenantID string, includeArchived bool) ([]AdapterEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AdapterEntry, 0, len(s.adapters))
	for key, a := range s.adapters {
		if !visible(tenantID, a.TenantID) {
			continue
		}
		arch, archived := s.archived[key]
		if archived && !includeArchived {
			continue
		}
		out = append(out, AdapterEntry{Adapter: a, Archived: archived, ArchivedAt: arch.ArchivedAt})
	}
	managed := s.managed.appendAdapters(nil, tenantID)
	for _, a := range managed {
		out = append(out, AdapterEntry{Adapter: a})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Adapter.Name < out[j].Adapter.Name })
	return out, nil
}

func (s *memoryStore) GetAdapter(ctx context.Context, tenantID, name string) (*Adapter, error) {
	entry, err := s.GetAdapterEntry(ctx, tenantID, name, false)
	if err != nil || entry == nil {
		return nil, err
	}
	a := entry.Adapter
	return &a, nil
}

func (s *memoryStore) GetAdapterEntry(_ context.Context, tenantID, name string, includeArchived bool) (*AdapterEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if item, ok := s.managed.connection(tenantID, name); ok {
		a := item.adapter(s.managed)
		return &AdapterEntry{Adapter: a}, nil
	}
	if includeArchived {
		if a, ok := s.adapters[storeKey(tenantID, name)]; ok {
			arch, archived := s.archived[storeKey(tenantID, name)]
			return &AdapterEntry{Adapter: a, Archived: archived, ArchivedAt: arch.ArchivedAt}, nil
		}
		if a, ok := s.adapters[storeKey("", name)]; ok {
			arch, archived := s.archived[storeKey("", name)]
			return &AdapterEntry{Adapter: a, Archived: archived, ArchivedAt: arch.ArchivedAt}, nil
		}
		return nil, nil
	}
	if a, ok := s.adapters[storeKey(tenantID, name)]; ok {
		if _, archived := s.archived[storeKey(tenantID, name)]; !archived {
			return &AdapterEntry{Adapter: a}, nil
		}
	}
	if a, ok := s.adapters[storeKey("", name)]; ok {
		if _, archived := s.archived[storeKey("", name)]; !archived {
			return &AdapterEntry{Adapter: a}, nil
		}
	}
	return nil, nil
}

func (s *memoryStore) PutAdapter(_ context.Context, a Adapter) error {
	if a.Name == "" {
		return fmt.Errorf("%w: adapter name required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.managed.conflicts(a) {
		return ErrConflict
	}
	key := storeKey(a.TenantID, a.Name)
	if _, archived := s.archived[key]; archived {
		return fmt.Errorf("%w: adapter %q is archived", ErrConflict, a.Name)
	}
	s.adapters[key] = a
	return nil
}

func (s *memoryStore) DeleteAdapter(_ context.Context, tenantID, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.managed.connection(tenantID, name); ok {
		return ErrConflict
	}
	key := storeKey(tenantID, name)
	delete(s.adapters, key)
	delete(s.archived, key)
	delete(s.probeState, key)
	delete(s.probeHistory, key)
	return nil
}

func (s *memoryStore) ArchiveAdapter(_ context.Context, tenantID, name string) (bool, error) {
	if name == "" {
		return false, fmt.Errorf("%w: adapter name required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.managed.connection(tenantID, name); ok {
		return false, ErrConflict
	}
	key := storeKey(tenantID, name)
	if _, ok := s.adapters[key]; !ok {
		return false, ErrNotFound
	}
	if s.archived == nil {
		s.archived = map[string]AdapterArchive{}
	}
	if _, already := s.archived[key]; already {
		return false, nil
	}
	s.archived[key] = AdapterArchive{ArchivedAt: time.Now().UTC()}
	delete(s.probeState, key)
	delete(s.probeHistory, key)
	return true, nil
}

func (s *memoryStore) RestoreAdapter(_ context.Context, tenantID, name string) (bool, error) {
	if name == "" {
		return false, fmt.Errorf("%w: adapter name required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := storeKey(tenantID, name)
	if _, ok := s.adapters[key]; !ok {
		return false, ErrNotFound
	}
	if _, archived := s.archived[key]; !archived {
		return false, nil
	}
	delete(s.archived, key)
	return true, nil
}

func (s *memoryStore) ClearAdapterProbeState(_ context.Context, tenantID, name string) error {
	if tenantID == "" || name == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := storeKey(tenantID, name)
	delete(s.probeState, key)
	delete(s.probeHistory, key)
	return nil
}

func (s *memoryStore) PutAdapterProbeState(_ context.Context, tenantID, name string, st AdapterProbeState) error {
	if tenantID == "" || name == "" {
		return fmt.Errorf("%w: probe state tenant and adapter name required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.probeState == nil {
		s.probeState = map[string]AdapterProbeState{}
	}
	key := storeKey(tenantID, name)
	s.probeState[key] = st
	if s.probeHistory == nil {
		s.probeHistory = map[string][]AdapterProbeState{}
	}
	h := append(s.probeHistory[key], st)
	// 并发探测下 CheckedAt 在锁外生成，入锁/追加顺序可能与时间顺序相反
	// ⇒ 按 CheckedAt 稳定升序归一后再截窗，保证窗口淘汰的是最旧记录，
	// 并与 /health 按 CheckedAt 取新的口径一致。
	sort.SliceStable(h, func(i, j int) bool { return h[i].CheckedAt.Before(h[j].CheckedAt) })
	if len(h) > maxAdapterProbeHistory {
		h = append([]AdapterProbeState(nil), h[len(h)-maxAdapterProbeHistory:]...)
	}
	s.probeHistory[key] = h
	return nil
}

func (s *memoryStore) GetAdapterProbeHistory(_ context.Context, tenantID, name string) ([]AdapterProbeState, error) {
	if tenantID == "" || name == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	h := s.probeHistory[storeKey(tenantID, name)]
	if len(h) == 0 {
		return nil, nil
	}
	return append([]AdapterProbeState(nil), h...), nil
}

func (s *memoryStore) GetAdapterProbeStates(_ context.Context, tenantID string) (map[string]AdapterProbeState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]AdapterProbeState{}
	prefix := tenantID + probeStateKeySep
	for k, st := range s.probeState {
		if tenantID != "" {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			out[strings.TrimPrefix(k, prefix)] = st
			continue
		}
		if i := strings.IndexByte(k, 0); i >= 0 {
			out[k[i+1:]] = st
		}
	}
	return out, nil
}

func (s *memoryStore) ListTools(_ context.Context, tenantID string) ([]Tool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Tool, 0, len(s.tools))
	for _, t := range s.tools {
		if visible(tenantID, t.TenantID) {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *memoryStore) GetTool(_ context.Context, tenantID, name string) (*Tool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if t, ok := s.tools[storeKey(tenantID, name)]; ok {
		return &t, nil
	}
	if t, ok := s.tools[storeKey("", name)]; ok {
		return &t, nil
	}
	return nil, nil
}

func (s *memoryStore) GetToolAnyTenant(_ context.Context, name string) (*Tool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for key, t := range s.tools {
		if strings.HasSuffix(key, "\x00"+name) {
			tt := t
			return &tt, nil
		}
	}
	return nil, nil
}

func (s *memoryStore) PutTool(_ context.Context, t Tool) error {
	if t.Name == "" {
		return fmt.Errorf("%w: tool name required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tools[storeKey(t.TenantID, t.Name)] = t
	return nil
}

func (s *memoryStore) DeleteTool(_ context.Context, tenantID, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tools, storeKey(tenantID, name))
	return nil
}

func (s *memoryStore) GetKeyByHash(_ context.Context, tenantID, hash string) (*Key, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.keyHash[tenantID+"\x00"+hash]
	if !ok {
		id, ok = s.keyHash["\x00"+hash]
	}
	if !ok {
		return nil, nil
	}
	k, ok := s.keys[id]
	if !ok {
		return nil, nil
	}
	return &k, nil
}

func (s *memoryStore) GetKey(_ context.Context, tenantID, id string) (*Key, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.keys[id]
	if !ok {
		return nil, nil
	}
	if k.TenantID != "" && k.TenantID != tenantID {
		return nil, nil
	}
	return &k, nil
}

func (s *memoryStore) ListKeys(_ context.Context, tenantID string) ([]Key, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Key, 0, len(s.keys))
	for _, k := range s.keys {
		if visible(tenantID, k.TenantID) {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *memoryStore) PutKey(_ context.Context, k Key) error {
	if k.ID == "" {
		return fmt.Errorf("%w: key id required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys[k.ID] = k
	if k.Hash != "" {
		s.keyHash[k.TenantID+"\x00"+k.Hash] = k.ID
		s.keyHash["\x00"+k.Hash] = k.ID
	}
	return nil
}

func (s *memoryStore) ListAgents(_ context.Context, tenantID string) ([]Agent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Agent, 0, len(s.agents))
	for _, a := range s.agents {
		if visible(tenantID, a.TenantID) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *memoryStore) GetAgent(_ context.Context, tenantID, id string) (*Agent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.agents[id]
	if !ok {
		return nil, nil
	}
	if a.TenantID != "" && a.TenantID != tenantID {
		return nil, nil
	}
	return &a, nil
}

func (s *memoryStore) PutAgent(_ context.Context, a Agent) error {
	if a.ID == "" {
		return fmt.Errorf("%w: agent id required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents[a.ID] = a
	return nil
}

func (s *memoryStore) DeleteAgent(_ context.Context, tenantID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.agents, id)
	return nil
}

func (s *memoryStore) ListSkills(_ context.Context, tenantID string) ([]Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Skill, 0, len(s.skills))
	for _, sk := range s.skills {
		if visible(tenantID, sk.TenantID) {
			out = append(out, sk)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *memoryStore) GetSkill(_ context.Context, tenantID, id string) (*Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sk, ok := s.skills[id]
	if !ok {
		return nil, nil
	}
	if sk.TenantID != "" && sk.TenantID != tenantID {
		return nil, nil
	}
	return &sk, nil
}

func (s *memoryStore) PutSkill(_ context.Context, sk Skill) error {
	if sk.ID == "" {
		return fmt.Errorf("%w: skill id required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skills[sk.ID] = sk
	return nil
}

func (s *memoryStore) DeleteSkill(_ context.Context, tenantID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.skills, id)
	return nil
}

func (s *memoryStore) GetApproval(_ context.Context, id string) (*Approval, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.approvals[id]
	if !ok {
		return nil, nil
	}
	return &a, nil
}

func (s *memoryStore) PutApproval(_ context.Context, a Approval) error {
	if a.ID == "" {
		return fmt.Errorf("%w: approval id required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.approvals[a.ID] = a
	return nil
}

// DecideApproval 原子地裁决一条待审审批（见 Store 接口的口径说明）。
func (s *memoryStore) DecideApproval(_ context.Context, id string, mutate func(*Approval) error) (*Approval, error) {
	if id == "" {
		return nil, fmt.Errorf("%w: approval id required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.approvals[id]
	if !ok {
		return nil, fmt.Errorf("%w: approval %q not found", ErrConflict, id)
	}
	// ★ 状态检查与写**必须**在同一个临界区 ⇒ 并发裁决只有一个能过。
	if a.Status != ApprovalPending {
		return nil, fmt.Errorf("%w: approval %q is not pending (status=%s)", ErrConflict, id, a.Status)
	}
	if mutate != nil {
		if err := mutate(&a); err != nil {
			return nil, err
		}
	}
	s.approvals[id] = a
	out := a
	return &out, nil
}

func (s *memoryStore) ListApprovals(_ context.Context, tenantID string) ([]Approval, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Approval, 0, len(s.approvals))
	for _, a := range s.approvals {
		if visible(tenantID, a.TenantID) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (s *memoryStore) PutBootstrap(_ context.Context, rec BootstrapRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bootstrap[rec.Kind+"\x00"+rec.Token] = rec
	return nil
}

func (s *memoryStore) GetBootstrap(_ context.Context, kind, token string) (*BootstrapRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.bootstrap[kind+"\x00"+token]
	if !ok {
		return nil, nil
	}
	return &rec, nil
}

func (s *memoryStore) DeleteBootstrap(_ context.Context, kind, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.bootstrap, kind+"\x00"+token)
	return nil
}

// ---------------------------------------------------------------------------
// 文件实现（原子落盘）
// ---------------------------------------------------------------------------

type fileStore struct {
	mu   sync.RWMutex
	path string
	data fileStoreData
}

type fileStoreData struct {
	Managed      managedItems                   `json:"managed,omitempty"`
	Sealed       map[string][]byte              `json:"sealed,omitempty"`
	Adapters     map[string]Adapter             `json:"adapters"`
	Archived     map[string]AdapterArchive      `json:"archived,omitempty"`
	Tools        map[string]Tool                `json:"tools"`
	Keys         map[string]Key                 `json:"keys"`
	Agents       map[string]Agent               `json:"agents"`
	Skills       map[string]Skill               `json:"skills"`
	Approvals    map[string]Approval            `json:"approvals"`
	Bootstrap    map[string]BootstrapRecord     `json:"bootstrap"`
	ProbeState   map[string]AdapterProbeState   `json:"probe_states,omitempty"`
	ProbeHistory map[string][]AdapterProbeState `json:"probe_history,omitempty"`
}

// NewFileStore 构造文件持久化的注册面。
//
// 落盘采用「临时文件 + rename」保证原子性；进程内所有写操作串行化。
func NewFileStore(path string) (Store, error) {
	s := &fileStore{
		path: path,
		data: fileStoreData{
			Managed:      managedItems{},
			Adapters:     map[string]Adapter{},
			Archived:     map[string]AdapterArchive{},
			Tools:        map[string]Tool{},
			Keys:         map[string]Key{},
			Agents:       map[string]Agent{},
			Skills:       map[string]Skill{},
			Approvals:    map[string]Approval{},
			Bootstrap:    map[string]BootstrapRecord{},
			ProbeState:   map[string]AdapterProbeState{},
			ProbeHistory: map[string][]AdapterProbeState{},
		},
	}
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &s.data); err != nil {
			return nil, fmt.Errorf("mcp: read store %s: %w", path, err)
		}
		s.ensureMaps()
		if err := s.data.Managed.cryptSecrets(s.data.Sealed, true); err != nil {
			return nil, err
		}
	case os.IsNotExist(err):
		// 首次启动：空注册面。
	default:
		return nil, fmt.Errorf("mcp: read store %s: %w", path, err)
	}
	return s, nil
}

func (s *fileStore) ensureMaps() {
	if s.data.Managed == nil {
		s.data.Managed = managedItems{}
	}
	if s.data.Adapters == nil {
		s.data.Adapters = map[string]Adapter{}
	}
	if s.data.Archived == nil {
		s.data.Archived = map[string]AdapterArchive{}
	}
	if s.data.Tools == nil {
		s.data.Tools = map[string]Tool{}
	}
	if s.data.Keys == nil {
		s.data.Keys = map[string]Key{}
	}
	if s.data.Agents == nil {
		s.data.Agents = map[string]Agent{}
	}
	if s.data.Skills == nil {
		s.data.Skills = map[string]Skill{}
	}
	if s.data.Approvals == nil {
		s.data.Approvals = map[string]Approval{}
	}
	if s.data.Bootstrap == nil {
		s.data.Bootstrap = map[string]BootstrapRecord{}
	}
	if s.data.ProbeState == nil {
		s.data.ProbeState = map[string]AdapterProbeState{}
	}
	if s.data.ProbeHistory == nil {
		s.data.ProbeHistory = map[string][]AdapterProbeState{}
	}
}

func (s *fileStore) persistLocked() error {
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("mcp: marshal store: %w", err)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mcp: mkdir store dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".mcp-store-*.tmp")
	if err != nil {
		return fmt.Errorf("mcp: temp store file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("mcp: write store file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("mcp: sync store file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("mcp: close store file: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("mcp: rename store file: %w", err)
	}
	return nil
}

func (s *fileStore) ListAdapters(ctx context.Context, tenantID string) ([]Adapter, error) {
	entries, err := s.ListAdapterEntries(ctx, tenantID, false)
	if err != nil {
		return nil, err
	}
	return adapterEntriesToAdapters(entries), nil
}

func (s *fileStore) ListAdapterEntries(_ context.Context, tenantID string, includeArchived bool) ([]AdapterEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AdapterEntry, 0, len(s.data.Adapters))
	for key, a := range s.data.Adapters {
		if !visible(tenantID, a.TenantID) {
			continue
		}
		arch, archived := s.data.Archived[key]
		if archived && !includeArchived {
			continue
		}
		out = append(out, AdapterEntry{Adapter: a, Archived: archived, ArchivedAt: arch.ArchivedAt})
	}
	managed := s.data.Managed.appendAdapters(nil, tenantID)
	for _, a := range managed {
		out = append(out, AdapterEntry{Adapter: a})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Adapter.Name < out[j].Adapter.Name })
	return out, nil
}

func (s *fileStore) GetAdapter(ctx context.Context, tenantID, name string) (*Adapter, error) {
	entry, err := s.GetAdapterEntry(ctx, tenantID, name, false)
	if err != nil || entry == nil {
		return nil, err
	}
	a := entry.Adapter
	return &a, nil
}

func (s *fileStore) GetAdapterEntry(_ context.Context, tenantID, name string, includeArchived bool) (*AdapterEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if item, ok := s.data.Managed.connection(tenantID, name); ok {
		a := item.adapter(s.data.Managed)
		return &AdapterEntry{Adapter: a}, nil
	}
	if includeArchived {
		if a, ok := s.data.Adapters[storeKey(tenantID, name)]; ok {
			arch, archived := s.data.Archived[storeKey(tenantID, name)]
			return &AdapterEntry{Adapter: a, Archived: archived, ArchivedAt: arch.ArchivedAt}, nil
		}
		if a, ok := s.data.Adapters[storeKey("", name)]; ok {
			arch, archived := s.data.Archived[storeKey("", name)]
			return &AdapterEntry{Adapter: a, Archived: archived, ArchivedAt: arch.ArchivedAt}, nil
		}
		return nil, nil
	}
	if a, ok := s.data.Adapters[storeKey(tenantID, name)]; ok {
		if _, archived := s.data.Archived[storeKey(tenantID, name)]; !archived {
			return &AdapterEntry{Adapter: a}, nil
		}
	}
	if a, ok := s.data.Adapters[storeKey("", name)]; ok {
		if _, archived := s.data.Archived[storeKey("", name)]; !archived {
			return &AdapterEntry{Adapter: a}, nil
		}
	}
	return nil, nil
}

func (s *fileStore) PutAdapter(_ context.Context, a Adapter) error {
	if a.Name == "" {
		return fmt.Errorf("%w: adapter name required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Managed.conflicts(a) {
		return ErrConflict
	}
	key := storeKey(a.TenantID, a.Name)
	if _, archived := s.data.Archived[key]; archived {
		return fmt.Errorf("%w: adapter %q is archived", ErrConflict, a.Name)
	}
	s.data.Adapters[key] = a
	return s.persistLocked()
}

func (s *fileStore) DeleteAdapter(_ context.Context, tenantID, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.Managed.connection(tenantID, name); ok {
		return ErrConflict
	}
	key := storeKey(tenantID, name)
	delete(s.data.Adapters, key)
	delete(s.data.Archived, key)
	delete(s.data.ProbeState, key)
	delete(s.data.ProbeHistory, key)
	return s.persistLocked()
}

func (s *fileStore) ArchiveAdapter(_ context.Context, tenantID, name string) (bool, error) {
	if name == "" {
		return false, fmt.Errorf("%w: adapter name required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.Managed.connection(tenantID, name); ok {
		return false, ErrConflict
	}
	key := storeKey(tenantID, name)
	if _, ok := s.data.Adapters[key]; !ok {
		return false, ErrNotFound
	}
	if s.data.Archived == nil {
		s.data.Archived = map[string]AdapterArchive{}
	}
	if _, already := s.data.Archived[key]; already {
		return false, nil
	}
	s.data.Archived[key] = AdapterArchive{ArchivedAt: time.Now().UTC()}
	delete(s.data.ProbeState, key)
	delete(s.data.ProbeHistory, key)
	if err := s.persistLocked(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *fileStore) RestoreAdapter(_ context.Context, tenantID, name string) (bool, error) {
	if name == "" {
		return false, fmt.Errorf("%w: adapter name required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := storeKey(tenantID, name)
	if _, ok := s.data.Adapters[key]; !ok {
		return false, ErrNotFound
	}
	if _, archived := s.data.Archived[key]; !archived {
		return false, nil
	}
	delete(s.data.Archived, key)
	if err := s.persistLocked(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *fileStore) ClearAdapterProbeState(_ context.Context, tenantID, name string) error {
	if tenantID == "" || name == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := storeKey(tenantID, name)
	_, hasState := s.data.ProbeState[key]
	_, hasHistory := s.data.ProbeHistory[key]
	if !hasState && !hasHistory {
		return nil
	}
	delete(s.data.ProbeState, key)
	delete(s.data.ProbeHistory, key)
	return s.persistLocked()
}

func (s *fileStore) PutAdapterProbeState(_ context.Context, tenantID, name string, st AdapterProbeState) error {
	if tenantID == "" || name == "" {
		return fmt.Errorf("%w: probe state tenant and adapter name required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ProbeState == nil {
		s.data.ProbeState = map[string]AdapterProbeState{}
	}
	key := storeKey(tenantID, name)
	s.data.ProbeState[key] = st
	if s.data.ProbeHistory == nil {
		s.data.ProbeHistory = map[string][]AdapterProbeState{}
	}
	h := append(s.data.ProbeHistory[key], st)
	// 同 memoryStore：按 CheckedAt 稳定升序归一后再截窗。
	sort.SliceStable(h, func(i, j int) bool { return h[i].CheckedAt.Before(h[j].CheckedAt) })
	if len(h) > maxAdapterProbeHistory {
		h = append([]AdapterProbeState(nil), h[len(h)-maxAdapterProbeHistory:]...)
	}
	s.data.ProbeHistory[key] = h
	return s.persistLocked()
}

func (s *fileStore) GetAdapterProbeHistory(_ context.Context, tenantID, name string) ([]AdapterProbeState, error) {
	if tenantID == "" || name == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	h := s.data.ProbeHistory[storeKey(tenantID, name)]
	if len(h) == 0 {
		return nil, nil
	}
	return append([]AdapterProbeState(nil), h...), nil
}

func (s *fileStore) GetAdapterProbeStates(_ context.Context, tenantID string) (map[string]AdapterProbeState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]AdapterProbeState{}
	prefix := tenantID + probeStateKeySep
	for k, st := range s.data.ProbeState {
		if tenantID != "" {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			out[strings.TrimPrefix(k, prefix)] = st
			continue
		}
		if i := strings.IndexByte(k, 0); i >= 0 {
			out[k[i+1:]] = st
		}
	}
	return out, nil
}

func (s *fileStore) ListTools(_ context.Context, tenantID string) ([]Tool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Tool, 0, len(s.data.Tools))
	for _, t := range s.data.Tools {
		if visible(tenantID, t.TenantID) {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *fileStore) GetTool(_ context.Context, tenantID, name string) (*Tool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if t, ok := s.data.Tools[storeKey(tenantID, name)]; ok {
		return &t, nil
	}
	if t, ok := s.data.Tools[storeKey("", name)]; ok {
		return &t, nil
	}
	return nil, nil
}

func (s *fileStore) GetToolAnyTenant(_ context.Context, name string) (*Tool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, t := range s.data.Tools {
		if t.Name == name {
			tt := t
			return &tt, nil
		}
	}
	return nil, nil
}

func (s *fileStore) PutTool(_ context.Context, t Tool) error {
	if t.Name == "" {
		return fmt.Errorf("%w: tool name required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Tools[storeKey(t.TenantID, t.Name)] = t
	return s.persistLocked()
}

func (s *fileStore) DeleteTool(_ context.Context, tenantID, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Tools, storeKey(tenantID, name))
	return s.persistLocked()
}

func (s *fileStore) GetKeyByHash(_ context.Context, tenantID, hash string) (*Key, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, k := range s.data.Keys {
		if k.Hash == hash && (k.TenantID == "" || k.TenantID == tenantID) {
			kk := k
			return &kk, nil
		}
	}
	return nil, nil
}

func (s *fileStore) GetKey(_ context.Context, tenantID, id string) (*Key, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	k, ok := s.data.Keys[id]
	if !ok {
		return nil, nil
	}
	if k.TenantID != "" && k.TenantID != tenantID {
		return nil, nil
	}
	return &k, nil
}

func (s *fileStore) ListKeys(_ context.Context, tenantID string) ([]Key, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Key, 0, len(s.data.Keys))
	for _, k := range s.data.Keys {
		if visible(tenantID, k.TenantID) {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *fileStore) PutKey(_ context.Context, k Key) error {
	if k.ID == "" {
		return fmt.Errorf("%w: key id required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Keys[k.ID] = k
	return s.persistLocked()
}

func (s *fileStore) ListAgents(_ context.Context, tenantID string) ([]Agent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Agent, 0, len(s.data.Agents))
	for _, a := range s.data.Agents {
		if visible(tenantID, a.TenantID) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *fileStore) GetAgent(_ context.Context, tenantID, id string) (*Agent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.data.Agents[id]
	if !ok {
		return nil, nil
	}
	if a.TenantID != "" && a.TenantID != tenantID {
		return nil, nil
	}
	return &a, nil
}

func (s *fileStore) PutAgent(_ context.Context, a Agent) error {
	if a.ID == "" {
		return fmt.Errorf("%w: agent id required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Agents[a.ID] = a
	return s.persistLocked()
}

func (s *fileStore) DeleteAgent(_ context.Context, tenantID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Agents, id)
	return s.persistLocked()
}

func (s *fileStore) ListSkills(_ context.Context, tenantID string) ([]Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Skill, 0, len(s.data.Skills))
	for _, sk := range s.data.Skills {
		if visible(tenantID, sk.TenantID) {
			out = append(out, sk)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *fileStore) GetSkill(_ context.Context, tenantID, id string) (*Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sk, ok := s.data.Skills[id]
	if !ok {
		return nil, nil
	}
	if sk.TenantID != "" && sk.TenantID != tenantID {
		return nil, nil
	}
	return &sk, nil
}

func (s *fileStore) PutSkill(_ context.Context, sk Skill) error {
	if sk.ID == "" {
		return fmt.Errorf("%w: skill id required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Skills[sk.ID] = sk
	return s.persistLocked()
}

func (s *fileStore) DeleteSkill(_ context.Context, tenantID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Skills, id)
	return s.persistLocked()
}

func (s *fileStore) GetApproval(_ context.Context, id string) (*Approval, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.data.Approvals[id]
	if !ok {
		return nil, nil
	}
	return &a, nil
}

func (s *fileStore) PutApproval(_ context.Context, a Approval) error {
	if a.ID == "" {
		return fmt.Errorf("%w: approval id required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Approvals[a.ID] = a
	return s.persistLocked()
}

// DecideApproval 原子地裁决一条待审审批（见 Store 接口的口径说明）。
func (s *fileStore) DecideApproval(_ context.Context, id string, mutate func(*Approval) error) (*Approval, error) {
	if id == "" {
		return nil, fmt.Errorf("%w: approval id required", ErrConflict)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Approvals[id]
	if !ok {
		return nil, fmt.Errorf("%w: approval %q not found", ErrConflict, id)
	}
	// ★ 状态检查与写**必须**在同一个临界区 ⇒ 并发裁决只有一个能过。
	if a.Status != ApprovalPending {
		return nil, fmt.Errorf("%w: approval %q is not pending (status=%s)", ErrConflict, id, a.Status)
	}
	if mutate != nil {
		if err := mutate(&a); err != nil {
			return nil, err
		}
	}
	s.data.Approvals[id] = a
	if err := s.persistLocked(); err != nil {
		return nil, err
	}
	out := a
	return &out, nil
}

func (s *fileStore) ListApprovals(_ context.Context, tenantID string) ([]Approval, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Approval, 0, len(s.data.Approvals))
	for _, a := range s.data.Approvals {
		if visible(tenantID, a.TenantID) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (s *fileStore) PutBootstrap(_ context.Context, rec BootstrapRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Bootstrap[rec.Kind+"\x00"+rec.Token] = rec
	return s.persistLocked()
}

func (s *fileStore) GetBootstrap(_ context.Context, kind, token string) (*BootstrapRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.data.Bootstrap[kind+"\x00"+token]
	if !ok {
		return nil, nil
	}
	return &rec, nil
}

func (s *fileStore) DeleteBootstrap(_ context.Context, kind, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Bootstrap, kind+"\x00"+token)
	return s.persistLocked()
}

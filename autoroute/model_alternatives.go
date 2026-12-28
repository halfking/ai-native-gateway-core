package autoroute

import (
	"context"
	"strings"
)

// ModelAlternativeRequest carries the already-classified request intent into a
// failure-time recommendation. Dispatch must not reclassify or use a hardcoded
// model sequence after the original model is exhausted.
type ModelAlternativeRequest struct {
	Task         TaskType
	Signals      ClassificationSignals
	Profile      Profile
	SessionID    string
	WorkType     string
	InitialModel string
	TriedModels  []string
	// PreferredModels is the ordered task/work-type candidate list selected at
	// request admission. Failure recovery uses this list before global reranking.
	PreferredModels []string
}

// RecommendModelAlternatives returns currently recommended canonical models,
// excluding models already exhausted by the dispatch request.
func (d *Decider) RecommendModelAlternatives(ctx context.Context, req ModelAlternativeRequest) ([]string, error) {
	if d == nil {
		return nil, ErrNoCandidates
	}
	idx, ok := d.index.(*Index)
	if !ok || idx == nil {
		return nil, ErrNoCandidates
	}
	if req.Task == "" {
		req.Task = TaskChat
	}
	if req.Profile == "" {
		req.Profile = ProfileSmart
	}

	topN := len(idx.Snapshot())
	if topN < 1 {
		topN = 1
	}
	hasModelPlan := len(req.PreferredModels) > 0
	recommended := idx.RecommendV2WithHints(ctx, req.Task, req.Signals, req.Profile, req.SessionID, topN,
		DecisionHints{FullCandidateSet: hasModelPlan})
	task, profile := string(req.Task), string(req.Profile)
	if d.overrideStore != nil {
		recommended = d.overrideStore.FilterBanned(recommended, task, profile)
	}
	// Admission already ordered the plan across tiers. Reapplying the
	// highest tier here lets an exhausted primary hide later fallbacks.
	if !hasModelPlan && d.workTypeRouteStore != nil {
		pins := []string(nil)
		if d.overrideStore != nil {
			pins = d.overrideStore.GetPins(task, profile)
		}
		recommended = d.workTypeRouteStore.ApplyTierPolicyWithWorkType(recommended, task, req.WorkType, pins)
	}
	if d.overrideStore != nil {
		recommended = d.overrideStore.PromotePins(recommended, task, profile)
	}
	if len(recommended) == 0 {
		return nil, ErrNoCandidates
	}
	_, initialIQ, initialFound := StandardIQMatch(req.InitialModel, 0)
	// Fail-open: if initial model isn't in the reference table (e.g., glm-5.3-flash),
	// treat it as IQ=0 and allow all alternatives. The reference table is a snapshot
	// (104 models); refusing alternatives for newer models causes session termination.
	// Aligns with standard_iq_gate.go fail-open philosophy (L14-16).
	if !initialFound {
		initialIQ = 0
	}

	excluded := make(map[string]struct{}, len(req.TriedModels))
	for _, model := range req.TriedModels {
		if model = strings.TrimSpace(model); model != "" {
			excluded[model] = struct{}{}
		}
	}
	eligible := make(map[string]struct{}, len(recommended))
	// Taxonomy fail-open（十六轮审计 E3，与 recommend_v2.go:127 的
	// 69007a3c2 同根因）：线上模型库缺该任务的 capability 词表时
	// TaskMatchScore 恒 0，下面这个 <=0 过滤会把非 chat 任务的候选
	// 全部剔除——503 建议列表恒空（fail-closed）。词表在候选池中
	// 无一代表时跳过该维度，让建议按 IQ/排除表决定，而不是把
	// 「无数据」误读成「不适合」。
	taskVocabularyPresent := true
	if req.Task != TaskChat {
		pool := make([]Candidate, 0, len(recommended))
		for _, candidate := range recommended {
			pool = append(pool, candidate.Candidate)
		}
		taskVocabularyPresent = TaskVocabularyRepresented(req.Task, pool)
	}
	for _, candidate := range recommended {
		model := strings.TrimSpace(candidate.Candidate.CanonicalName)
		if model == "" {
			continue
		}
		if _, skip := excluded[model]; skip {
			continue
		}
		_, candidateIQ, candidateFound := StandardIQMatch(model, 0)
		if !candidateFound || candidateIQ < initialIQ {
			continue
		}
		if req.Task != TaskChat && taskVocabularyPresent &&
			TaskMatchScore(req.Task, candidate.Candidate.Tags) <= 0 {
			continue
		}
		eligible[model] = struct{}{}
	}
	models := orderedEligibleModels(req.PreferredModels, recommended, eligible)
	if len(models) == 0 {
		return nil, ErrNoCandidates
	}
	return models, nil
}

func orderedEligibleModels(preferred []string, recommended []ScoredCandidate, eligible map[string]struct{}) []string {
	if len(preferred) == 0 {
		preferred = make([]string, 0, len(recommended))
		for _, candidate := range recommended {
			preferred = append(preferred, candidate.Candidate.CanonicalName)
		}
	}
	models := make([]string, 0, len(preferred))
	seen := make(map[string]struct{}, len(preferred))
	for _, model := range preferred {
		model = strings.TrimSpace(model)
		if _, ok := eligible[model]; !ok {
			continue
		}
		if _, duplicate := seen[model]; duplicate {
			continue
		}
		seen[model] = struct{}{}
		models = append(models, model)
	}
	return models
}

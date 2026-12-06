package autoroute

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type workTypePromptRules struct {
	label       string
	keywords    []string
	distinctive map[string]struct{}
}

// markDistinctiveWorkTypeKeywords runs at catalog refresh. A keyword provides
// stronger evidence when only its work type's label or key contains that term.
func (s *wtRouteSnapshot) markDistinctiveWorkTypeKeywords() {
	catalog := make(map[string]string, len(s.workTypePrompts))
	separators := strings.NewReplacer("_", " ", "-", " ", ".", " ")
	for key, rule := range s.workTypePrompts {
		catalog[key] = rule.label + "\n" + separators.Replace(strings.ToLower(key))
	}

	owners := make(map[string]string)
	for key, rule := range s.workTypePrompts {
		for _, keyword := range rule.keywords {
			owner, checked := owners[keyword]
			if !checked {
				owner = uniqueWorkTypeLabel(keyword, catalog)
				owners[keyword] = owner
			}
			if owner == key {
				if rule.distinctive == nil {
					rule.distinctive = make(map[string]struct{})
				}
				rule.distinctive[keyword] = struct{}{}
			}
		}
		s.workTypePrompts[key] = rule
	}
}

func uniqueWorkTypeLabel(keyword string, catalog map[string]string) string {
	owner := ""
	for key, labelAndKey := range catalog {
		if matchesWorkTypeKeyword(labelAndKey, keyword) {
			if owner != "" {
				return ""
			}
			owner = key
		}
	}
	return owner
}

// MatchWorkType checks an explicit key or matches a single enabled work type
// against the latest user message. Labels and distinctive keywords outrank
// general keywords. Competing evidence of the same strength is ambiguous.
func (d *Decider) MatchWorkType(explicitKey, latestUserPrompt string) string {
	if d == nil || d.workTypeRouteStore == nil {
		return ""
	}
	snapshot := d.workTypeRouteStore.snapshot.Load()
	if snapshot == nil {
		return ""
	}
	if key := strings.TrimSpace(explicitKey); key != "" {
		if isSupportedTaskType(snapshot.workTypeL1[key]) {
			return key
		}
		return ""
	}

	if latestUserPrompt == "" || len(latestUserPrompt) > 32*1024 {
		return ""
	}
	prompt := strings.ToLower(latestUserPrompt)
	matched, strongest := "", 0
	for key, rule := range snapshot.workTypePrompts {
		if !isSupportedTaskType(snapshot.workTypeL1[key]) {
			continue
		}
		strength := rule.matchStrength(prompt)
		if strength > strongest {
			matched, strongest = key, strength
		} else if strength != 0 && strength == strongest {
			matched = ""
		}
	}
	return matched
}

func (r workTypePromptRules) matchStrength(prompt string) int {
	const weak, strong = 1, 2
	if matchesWorkTypeKeyword(prompt, r.label) {
		return strong
	}
	strength := 0
	for _, keyword := range r.keywords {
		if matchesWorkTypeKeyword(prompt, keyword) {
			if _, distinct := r.distinctive[keyword]; distinct {
				return strong
			}
			strength = weak
		}
	}
	return strength
}

func matchesWorkTypeKeyword(prompt, keyword string) bool {
	if keyword == "" {
		return false
	}
	// Chinese, Japanese and Korean commonly omit word separators.
	if strings.ContainsFunc(keyword, func(r rune) bool {
		return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
	}) {
		return strings.Contains(prompt, keyword)
	}
	isWordCharacter := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_'
	}
	for offset := 0; offset < len(prompt); {
		index := strings.Index(prompt[offset:], keyword)
		if index < 0 {
			return false
		}
		start := offset + index
		end := start + len(keyword)
		before, _ := utf8.DecodeLastRuneInString(prompt[:start])
		after, _ := utf8.DecodeRuneInString(prompt[end:])
		if !isWordCharacter(before) && !isWordCharacter(after) {
			return true
		}
		offset = end
	}
	return false
}

// HasWorkTypeRoutes reports whether the exact key has a configured or fresh
// learned policy. Curated routes inherited through the L1 do not qualify.
func (d *Decider) HasWorkTypeRoutes(key string) bool {
	if d == nil || d.workTypeRouteStore == nil {
		return false
	}
	store := d.workTypeRouteStore
	snapshot := store.snapshot.Load()
	key = strings.TrimSpace(key)
	if snapshot == nil || !isSupportedTaskType(snapshot.workTypeL1[key]) {
		return false
	}
	if len(snapshot.byWorkTypeKey[key]) > 0 {
		return true
	}
	for _, candidate := range store.learnedCandidates(key) {
		if _, configured := snapshot.configuredModels[key][normalizeCanonicalName(candidate.CanonicalName)]; !configured {
			return true
		}
	}
	return false
}

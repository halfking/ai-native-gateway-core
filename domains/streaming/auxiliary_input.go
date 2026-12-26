package streaming

import (
	"context"
	"encoding/json"

	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/provider"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
)

// Vectors and audio cannot restore placeholders. Apply the same tenant rules
// once before retries, without storing a reversible session dictionary.
type auxiliaryInput struct {
	kernel    *seckernel.Kernel
	sanitizer *sanitize.Sanitizer
}

func newAuxiliaryInput(detector *sanitize.PatternDetector, k *seckernel.Kernel) auxiliaryInput {
	if detector == nil {
		detector = sanitize.NewPatternDetector()
	}
	s, _ := sanitize.NewSanitizer(detector) // non-nil detector
	return auxiliaryInput{kernel: k, sanitizer: s}
}

// WireAuxiliaryInput replaces the built-in rules with the gateway's tenant rules.
func WireAuxiliaryInput(emb *EmbeddingsHandler, audio *AudioService, detector *sanitize.PatternDetector, k *seckernel.Kernel) {
	guard := newAuxiliaryInput(detector, k)
	if emb != nil {
		emb.inputGuard = guard
	}
	if audio != nil {
		audio.inputGuard = guard
	}
}

func (g auxiliaryInput) prepare(ctx context.Context, tenant string, candidates []provider.Candidate) context.Context {
	if tenant == "" {
		tenant = "default"
	}
	ctx = sanitize.WithAuthenticatedTenant(ctx, tenant)
	if g.kernel.ProfileForTenant(tenant) == seckernel.ProfileBank || seckernel.RequestSnapshotFromContext(ctx).ProfileOf() == seckernel.ProfileBank {
		return ctx
	}
	return provider.PinLocalInference(ctx, candidates)
}

func (g auxiliaryInput) protect(ctx context.Context, text *string) error {
	if *text == "" || inferencepath.Local(ctx) {
		return nil
	}
	result, err := g.sanitizer.SanitizeInput(ctx, *text)
	if err != nil {
		return err
	}
	*text = result.SanitizedText
	return nil
}

func (g auxiliaryInput) embedding(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	if inferencepath.Local(ctx) {
		return raw, nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if err := g.protect(ctx, &text); err != nil {
			return nil, err
		}
		return json.Marshal(text)
	}
	var texts []string
	if err := json.Unmarshal(raw, &texts); err != nil {
		// Numeric token IDs are already encoded. Never stringify or mask them.
		var ids []int
		var batches [][]int
		if json.Unmarshal(raw, &ids) == nil || json.Unmarshal(raw, &batches) == nil {
			return raw, nil
		}
		return nil, err
	}
	for i := range texts {
		if err := g.protect(ctx, &texts[i]); err != nil {
			return nil, err
		}
	}
	return json.Marshal(texts)
}

func (g auxiliaryInput) speech(ctx context.Context, req *SynthesizeRequest, candidates []provider.Candidate) error {
	if err := g.protect(ctx, &req.Input); err != nil {
		return err
	}
	for _, c := range candidates {
		// Only the voice-design mode treats voice as a free-form prompt.
		if preferChatAudioBridge(c) && xiaomiTTSModeForModel(c.RawModel) == xiaomiTTSVoiceDesign {
			return g.protect(ctx, &req.Voice)
		}
	}
	return nil
}

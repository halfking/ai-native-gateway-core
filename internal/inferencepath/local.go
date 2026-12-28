// Package inferencepath constrains where a request containing unmasked model
// input may go. The scope is request-local, never taken from a header or body.
package inferencepath

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
)

type Target struct {
	ProviderID   int
	CredentialID int
	Model        string
	BaseURL      string
}

type scopeKey struct{}

// Pin receives only targets verified by the provider resolver.
func Pin(ctx context.Context, targets []Target) context.Context {
	if len(targets) == 0 || Local(ctx) {
		return ctx
	}
	return context.WithValue(ctx, scopeKey{}, slices.Clone(targets))
}

func targets(ctx context.Context) []Target {
	if ctx == nil {
		return nil
	}
	list, _ := ctx.Value(scopeKey{}).([]Target)
	return list
}

func Local(ctx context.Context) bool { return len(targets(ctx)) > 0 }

// MarshalWithModel takes ownership of the top-level fields. Some runtimes
// match keys case-insensitively, so forward exactly one model selector.
// RawMessage preserves nested metadata and the precision of numeric options.
func MarshalWithModel(fields map[string]json.RawMessage, name string) ([]byte, error) {
	if fields == nil {
		return nil, errors.New("model request must be a JSON object")
	}
	for k := range fields {
		if strings.EqualFold(k, "model") {
			delete(fields, k)
		}
	}
	fields["model"], _ = json.Marshal(name)
	return json.Marshal(fields)
}

// DiagnosticText omits free text that can echo local prompts. Callers keep
// structured status and retry metadata, and classify the original error.
func DiagnosticText(ctx context.Context, text string) string {
	if Local(ctx) {
		return ""
	}
	return text
}

// Inherit keeps the dispatcher's cancellation and deadline, while preserving
// the ingress restriction across detached attempts and retries.
func Inherit(ctx, original context.Context) context.Context {
	if list := targets(original); len(list) > 0 {
		return context.WithValue(ctx, scopeKey{}, list)
	}
	return ctx
}

func Allowed(ctx context.Context, target Target) bool {
	list := targets(ctx)
	return len(list) == 0 || slices.Contains(list, target)
}

// AllowedURL checks the actual HTTP origin after protocol-specific URL building.
func AllowedURL(ctx context.Context, u *url.URL) bool {
	list := targets(ctx)
	if len(list) == 0 {
		return true
	}
	if u != nil && u.User == nil && u.Host != "" {
		for _, target := range list {
			base, err := url.Parse(target.BaseURL)
			if err == nil && base.Scheme == u.Scheme && strings.EqualFold(base.Host, u.Host) {
				return true
			}
		}
	}
	return false
}

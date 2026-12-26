// Package inferencepath constrains where a request containing unmasked model
// input may go. The scope is request-local, never taken from a header or body.
package inferencepath

import (
	"context"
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

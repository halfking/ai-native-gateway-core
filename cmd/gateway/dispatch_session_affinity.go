package main

import (
	"context"

	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/session"
)

type sessionPreferenceAffinitySink struct {
	preference *session.SessionPreference
}

func (s sessionPreferenceAffinitySink) RecordSuccess(ctx context.Context, sessionID string, credential dispatch.CredentialRef, model string) error {
	return s.preference.Set(ctx, sessionID, credential.CredentialID, model)
}

func (s sessionPreferenceAffinitySink) Invalidate(ctx context.Context, sessionID string, credentialID int) error {
	current, found := s.preference.Get(ctx, sessionID)
	if !found || current == nil || current.CredentialID != credentialID {
		return nil
	}
	return s.preference.Delete(ctx, sessionID)
}

// RecordDegrade records a model-level degradation so a later request can
// switch back to the original model once it is routable again.
//
// 2026-12-22 (L461): the session preference store keeps the credential/model
// of the last successful turn; this adds the **model-level** memory (the
// model the session originally asked for) in a separate key, so the
// per-success write of session_pref cannot clobber it.
func (s sessionPreferenceAffinitySink) RecordDegrade(ctx context.Context, sessionID string, originalModel string, fallbackModel string, reason string) error {
	return s.preference.MarkDegraded(ctx, sessionID, originalModel, fallbackModel, reason)
}

package ir

import (
	"encoding/base64"
	"strconv"
	"strings"
)

// Gemini 3 attaches an opaque thoughtSignature to functionCall parts and
// rejects the follow-up turn unless the same signature is echoed back on the
// historical functionCall part.
//
// OpenAI/Anthropic clients only echo the tool call ID back on the tool result,
// so the signature rides inside the ID:
//
//	<id>__ts<len(base64payload)>__<base64url(signature)>
//
// The explicit payload-length segment lets decode reject IDs truncated or
// mutated by a client: a partial payload must never be decoded into a bogus
// signature.
const geminiSignatureMarker = "__ts"

// geminiSignCallID embeds signature into id. An empty id or signature leaves
// the ID unchanged.
func geminiSignCallID(id, signature string) string {
	if id == "" || signature == "" {
		return id
	}
	enc := base64.RawURLEncoding.EncodeToString([]byte(signature))
	return id + geminiSignatureMarker + strconv.Itoa(len(enc)) + "__" + enc
}

// geminiUnsignCallID extracts the signature embedded by geminiSignCallID.
// When the ID carries no well-formed suffix (absent, truncated, or mutated),
// it returns (id, "", false) with the original ID unchanged.
func geminiUnsignCallID(id string) (string, string, bool) {
	for from := 0; from < len(id); {
		rel := strings.Index(id[from:], geminiSignatureMarker)
		if rel < 0 {
			break
		}
		idx := from + rel
		if idx > 0 {
			rest := id[idx+len(geminiSignatureMarker):]
			if sep := strings.Index(rest, "__"); sep > 0 {
				payload := rest[sep+2:]
				if n, err := strconv.Atoi(rest[:sep]); err == nil && n == len(payload) {
					if raw, err := base64.RawURLEncoding.DecodeString(payload); err == nil && len(raw) > 0 {
						return id[:idx], string(raw), true
					}
				}
			}
		}
		from = idx + len(geminiSignatureMarker)
	}
	return id, "", false
}

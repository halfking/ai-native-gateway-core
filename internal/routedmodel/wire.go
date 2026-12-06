// Package routedmodel defines the gateway metadata for an Auto response's serving model.
package routedmodel

import (
	"encoding/json"
	"strings"
	"unicode"

	"github.com/kaixuan/llm-gateway-go/modelname"
)

const Header = "X-Gw-Routed-Model"
const CommentPrefix = ": gw-routed-model: "
const PreviewCommentPrefix = ": gw-routed-model-preview: "

// Canonical accepts the catalog name of the candidate that served the response.
func Canonical(catalogName string) string {
	model := modelname.CanonicalizeClientModel(catalogName)
	if model == "auto" || strings.HasPrefix(model, "auto/") || strings.ContainsFunc(model, unicode.IsControl) {
		return ""
	}
	return model
}

func Comment(prefix, model string) string {
	if model == "" {
		return ""
	}
	encoded, _ := json.Marshal(model)
	return prefix + string(encoded) + "\n\n"
}

func IsComment(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, CommentPrefix) || strings.HasPrefix(trimmed, PreviewCommentPrefix)
}

// WithoutComments removes reserved metadata from legacy cached upstream bodies.
func WithoutComments(body string) string {
	if !strings.Contains(body, ": gw-routed-model") {
		return body
	}
	var filtered strings.Builder
	for len(body) > 0 {
		end := strings.IndexAny(body, "\r\n")
		if end < 0 {
			end = len(body)
		} else if body[end] == '\r' && end+1 < len(body) && body[end+1] == '\n' {
			end += 2
		} else {
			end++
		}
		line := body[:end]
		if !IsComment(line) {
			filtered.WriteString(line)
		}
		body = body[end:]
	}
	return filtered.String()
}

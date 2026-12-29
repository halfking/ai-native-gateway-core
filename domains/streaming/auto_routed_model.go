package streaming

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/internal/routedmodel"
	"github.com/kaixuan/llm-gateway-go/internal/sse"
)

func (h *ChatHandler) recordPendingRoutedModel(ctx context.Context, tenantID, sessionID, requestID, model string) {
	if model == "" || sessionID == "" || h.executor == nil || !h.executor.PendingStore.Enabled() {
		return
	}
	cacheCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Millisecond)
	defer cancel()
	if err := h.executor.PendingStore.RecordRoutedModel(cacheCtx, tenantID, sessionID, requestID, model); err != nil {
		slog.Debug("pending routed model unavailable", "request_id", requestID, "error", err)
	}
}

func autoRoutedModel(logCtx *RequestLogContext, result *executors.ExecuteResult) string {
	if logCtx == nil || !logCtx.IsAutoRequest || result == nil || result.CachedReplay {
		return ""
	}
	return routedmodel.Canonical(result.Candidate.StandardizedName)
}

type autoRoutedStreamModel struct {
	mu      sync.Mutex
	preview string
}

// onFirstSemantic combines the dispatch candidate with verified client-visible
// content. The observation runs below output interception and ignores metadata.
func (s *autoRoutedStreamModel) onFirstSemantic(logCtx *RequestLogContext, stream *preStreamKeepalive, output http.ResponseWriter, protocol ClientProtocol) func(string) {
	writer, ok := output.(*interceptingStreamWriter)
	if logCtx == nil || !logCtx.IsAutoRequest || !ok {
		return nil
	}
	publish := func(model string) {
		if model == "" {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if model == s.preview {
			return
		}
		frame := routedmodel.Comment(routedmodel.PreviewCommentPrefix, model)
		if stream != nil {
			if stream.session.WriteTransportFrame(frame) == nil {
				s.preview = model
			}
		} else if safeWriteSSE(writer.ctx, writer.Unwrap(), frame) {
			s.preview = model
			_ = http.NewResponseController(writer.Unwrap()).Flush()
		}
	}
	var model string
	var visible bool
	writer.onApprovedFrame = func(frames []byte) {
		for len(frames) > 0 {
			end, ok := sse.FrameEndAtEOF(frames)
			if !ok {
				return
			}
			class := approvedRoutedFrameClass(protocol, frames[:end])
			if class == FrameClassContent || class == FrameClassToolCall {
				visible = true
				writer.onApprovedFrame = nil
				publish(model)
				return
			}
			frames = frames[end:]
		}
	}
	return func(name string) {
		model = name
		if visible {
			publish(model)
		}
	}
}

func approvedRoutedFrameClass(protocol ClientProtocol, frame []byte) FrameClass {
	class := ClassifyClientFrame(protocol, string(frame))
	if class != FrameClassUnknown || protocol == ProtocolOpenAIChat {
		return class
	}
	if _, hasName := sseEventName(string(frame)); hasName {
		return class
	}
	// Some native suppliers carry the event type only in the JSON payload.
	// Interpret known typed content without changing the forwarded frame.
	payload, hasData, _ := sse.ParseDataFrame(frame)
	var event struct {
		Type string `json:"type"`
	}
	if !hasData || json.Unmarshal(payload, &event) != nil || event.Type == "" || strings.ContainsAny(event.Type, "\r\n") {
		return class
	}
	return ClassifyClientFrame(protocol, "event: "+event.Type+"\ndata: "+string(payload)+"\n\n")
}

func writeRoutedStreamModel(ctx context.Context, w http.ResponseWriter, model string) {
	if model != "" && safeWriteSSE(ctx, w, routedmodel.Comment(routedmodel.CommentPrefix, model)) {
		_ = http.NewResponseController(w).Flush()
	}
}

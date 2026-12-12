package admin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/domains/reconciliation"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

func (h *Handler) handleProviderInvoices(w http.ResponseWriter, r *http.Request) {
	if !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "supplier invoice evidence requires platform access", nil)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()
	if r.Method == http.MethodPost {
		h.importProviderInvoice(ctx, w, r)
		return
	}
	h.readProviderInvoices(ctx, w, r)
}

func (h *Handler) importProviderInvoice(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var input reconciliation.InvoiceInput
	if err := readJSONRequired(r, &input); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid invoice JSON", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	if input.Day != "" && input.Timezone == "" {
		input.Timezone = settings.SystemTimezoneName()
	}
	out, err := reconciliation.ImportInvoice(ctx, h.db, input, platformEvidenceActor(r))
	switch {
	case errors.Is(err, reconciliation.ErrInvalidInvoice):
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
	case errors.Is(err, reconciliation.ErrInvoiceConflict):
		respPkg.WriteJSONError(w, http.StatusConflict, err.Error(), nil)
	case err != nil:
		slog.ErrorContext(ctx, "supplier invoice import failed", "error", err, "provider_id", input.ProviderID)
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "invoice import unavailable", nil)
	case out.Created:
		respPkg.WriteJSON(w, http.StatusCreated, out)
	default:
		respPkg.WriteJSON(w, http.StatusOK, out)
	}
}

func platformEvidenceActor(r *http.Request) string {
	if auth := GetAuthContext(r); auth.UserID > 0 {
		return "user:" + strconv.Itoa(auth.UserID)
	}
	return "admin-key"
}

func (h *Handler) readProviderInvoices(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query()
	limit, offset := 200, 0
	if p.Has("limit") {
		limit, _ = strconv.Atoi(p.Get("limit"))
		if limit < 1 || limit > 2000 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "limit must be between 1 and 2000", nil)
			return
		}
	}
	if p.Has("offset") {
		var err error
		offset, err = strconv.Atoi(p.Get("offset"))
		if err != nil || offset < 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "offset must be a non-negative integer", nil)
			return
		}
	}
	format := p.Get("format")
	if raw := p.Get("invoice_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil || p.Has("month") || p.Has("day") || p.Has("timezone") || p.Has("provider_id") {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "use a valid invoice_id without period or provider filters", nil)
			return
		}
		if format != "" && format != "json" && format != "csv" && format != "csv-summary" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "format must be json, csv, or csv-summary", nil)
			return
		}
		if h.db == nil {
			respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
			return
		}
		report, err := reconciliation.ReadInvoiceReport(ctx, h.db, id, limit, offset)
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "invoice not found", nil)
		} else if err != nil {
			slog.ErrorContext(ctx, "supplier invoice report failed", "error", err, "invoice_id", id)
			respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "invoice report unavailable", nil)
		} else if format == "csv" || format == "csv-summary" {
			writeProviderInvoiceCSV(w, id, report, format == "csv-summary")
		} else {
			respPkg.WriteJSON(w, http.StatusOK, report)
		}
		return
	}
	month, day, zone := p.Get("month"), p.Get("day"), p.Get("timezone")
	if p.Has("day") == p.Has("month") || (p.Has("timezone") && !p.Has("day")) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "provide exactly one day or month", nil)
		return
	}
	var providerID int64
	if p.Has("provider_id") {
		id, err := strconv.ParseInt(p.Get("provider_id"), 10, 64)
		if err != nil || id <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "provider_id must be a positive integer", nil)
			return
		}
		providerID = id
	} else if p.Has("month") {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "provider_id is required for a monthly invoice list", nil)
		return
	}
	if zone == "" {
		if p.Has("day") {
			zone = settings.SystemTimezoneName()
		} else {
			zone = reconciliation.DefaultMonthTimezone
		}
	}
	period, bounds := month, reconciliation.NaturalMonth
	if p.Has("day") {
		period, bounds = day, reconciliation.NaturalDay
	}
	if _, _, err := bounds(period, zone); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if format != "" && format != "json" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invoice_id is required for CSV export", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	var items []json.RawMessage
	var err error
	result := map[string]any{"limit": limit, "offset": offset}
	if providerID > 0 {
		result["provider_id"] = providerID
	}
	if day != "" {
		items, err = reconciliation.ListDailyInvoices(ctx, h.db, providerID, day, zone, limit, offset)
		result["day"], result["timezone"] = day, zone
	} else {
		items, err = reconciliation.ListInvoices(ctx, h.db, providerID, month, limit, offset)
		result["month"] = month
	}
	if err != nil {
		slog.ErrorContext(ctx, "supplier invoice list failed", "error", err, "provider_id", providerID)
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "invoice list unavailable", nil)
		return
	}
	result["items"] = items
	respPkg.WriteJSON(w, http.StatusOK, result)
}

func writeProviderInvoiceCSV(w http.ResponseWriter, id uuid.UUID, report reconciliation.InvoiceReport, summary bool) {
	name, view := "supplier-invoice-lines", "page"
	var data []byte
	var err error
	if summary {
		name, view = "supplier-invoice-summary", "summary"
		data, err = requestReconciliationSummaryCSV(report.Summary)
	} else {
		data, err = reconciliationRowsCSV([]string{"line_ref", "kind", "provider_request_id", "invoice_amount", "invoice_currency", "model", "description",
			"match_status", "attempt_id", "sent_at", "credential_id", "captured_estimate", "estimated_currency", "captured_reported", "reported_currency", "reported_semantics", "comparable_estimate", "comparable_reported",
			"estimated_minus_invoiced_amount", "reported_minus_invoiced_amount", "bucket_sent_attempts", "bucket_input_tokens", "bucket_output_tokens",
			"bucket_observed_sends", "bucket_observed_input", "bucket_observed_output", "bucket_attempts_without_model", "bucket_unconfirmed_attempts",
			"bucket_sends_without_comparable_estimate", "bucket_sends_without_comparable_report", "estimate_basis",
			"bucket_audio_input_duration_us", "bucket_observed_audio_input_duration_us",
			"bucket_audio_billed_duration_us", "bucket_observed_audio_billed_duration_us",
			"bucket_audio_output_duration_us", "bucket_observed_audio_output_duration_us",
			"bucket_generated_images", "bucket_observed_generated_images",
			"bucket_video_output_duration_us", "bucket_observed_video_output_duration_us"}, report.Lines)
	}
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "invoice export unavailable", nil)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`-`+id.String()+`.csv"`)
	w.Header().Set("X-Invoice-ID", id.String())
	if !report.ReadAt.IsZero() {
		w.Header().Set("X-Report-Read-At", report.ReadAt.Format(time.RFC3339Nano))
	}
	w.Header().Set("X-Report-Export", view)
	w.Header().Set("X-Report-Limit", strconv.Itoa(report.Limit))
	w.Header().Set("X-Report-Offset", strconv.Itoa(report.Offset))
	_, _ = w.Write(data)
}

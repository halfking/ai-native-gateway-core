package admin

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
)

// TestHandleRoutingProbe_DistinguishesNoProviderFromDBError pins the
// 2026-12-29 low-risk closeout for admin/routing.go: only an empty result
// (ErrNoRows) may answer 503 "no available provider for model"; any other
// lookup failure must surface as a 500 via writeInternalErr instead of being
// disguised as "no provider", which used to hide DB outages from operators.
func TestHandleRoutingProbe_DistinguishesNoProviderFromDBError(t *testing.T) {
	const queryPattern = `(?s)SELECT c\.id, c\.provider_id, p\.base_url`
	newReq := func() *http.Request {
		return httptest.NewRequest(http.MethodPost, "/api/routing/probe", bytes.NewBufferString(`{"model":"glm-4-flash"}`))
	}

	t.Run("ErrNoRows -> 503 no available provider", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()
		mock.ExpectQuery(queryPattern).WithArgs("glm-4-flash").WillReturnError(pgx.ErrNoRows)

		h := &Handler{routingProbeDB: mock}
		rr := httptest.NewRecorder()
		h.handleRoutingProbe(rr, newReq())
		if rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d body=%s", rr.Code, rr.Body.String())
		}
		if !strings.Contains(rr.Body.String(), "no available provider for model") {
			t.Fatalf("expected no-provider detail, got %s", rr.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("DB error -> 500 internal", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()
		mock.ExpectQuery(queryPattern).WithArgs("glm-4-flash").WillReturnError(errors.New("connection reset by peer"))

		h := &Handler{routingProbeDB: mock}
		rr := httptest.NewRecorder()
		h.handleRoutingProbe(rr, newReq())
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d body=%s", rr.Code, rr.Body.String())
		}
		if !strings.Contains(rr.Body.String(), "route probe provider lookup failed") {
			t.Fatalf("expected internal lookup detail, got %s", rr.Body.String())
		}
		if strings.Contains(rr.Body.String(), "no available provider for model") {
			t.Fatalf("DB error must not be reported as no-provider: %s", rr.Body.String())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("no db configured -> 503", func(t *testing.T) {
		h := &Handler{}
		rr := httptest.NewRecorder()
		h.handleRoutingProbe(rr, newReq())
		if rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d body=%s", rr.Code, rr.Body.String())
		}
		if !strings.Contains(rr.Body.String(), "database not configured") {
			t.Fatalf("expected database not configured detail, got %s", rr.Body.String())
		}
	})
}

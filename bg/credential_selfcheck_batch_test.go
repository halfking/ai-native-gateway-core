package bg

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v4"
)

type selfcheckAcquireErrorPool struct {
	acquires int
}

func (p *selfcheckAcquireErrorPool) Acquire(context.Context) (credentialSelfcheckConn, error) {
	p.acquires++
	return nil, errors.New("connection pool unavailable")
}

type selfcheckLockedRow struct{}

func (selfcheckLockedRow) Scan(dest ...any) error {
	if len(dest) != 1 {
		return errors.New("expected one scan destination")
	}
	value, ok := dest[0].(*bool)
	if !ok {
		return errors.New("expected bool scan destination")
	}
	*value = true
	return nil
}

type selfcheckLockedConn struct{}

func (selfcheckLockedConn) QueryRow(context.Context, string, ...any) pgx.Row {
	return selfcheckLockedRow{}
}

func (selfcheckLockedConn) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (selfcheckLockedConn) Release(bool) {}

type selfcheckLockedPool struct {
	acquires int
}

func (p *selfcheckLockedPool) Acquire(context.Context) (credentialSelfcheckConn, error) {
	p.acquires++
	return selfcheckLockedConn{}, nil
}

func TestCycleOnceStopsBatchAfterConnectionAcquireError(t *testing.T) {
	w, mock := newSelfcheckMock(t)
	defer mock.Close()

	mock.ExpectQuery("model_name = 'cred-'[\\s\\S]*LIMIT \\$2").
		WithArgs(pgxmock.AnyArg(), credentialSelfcheckCandidateScanLimit(credentialSelfcheckBatchSize)).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(11).AddRow(12))

	pool := &selfcheckAcquireErrorPool{}
	w.connPool = pool
	w.stopCh = make(chan struct{})
	w.cycleOnce(context.Background())

	if pool.acquires != 1 {
		t.Fatalf("connection acquire attempts = %d, want 1 after the first pool error", pool.acquires)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestCycleOnceStopsBatchAfterPreHTTPDatabaseError(t *testing.T) {
	w, mock := newSelfcheckMock(t)
	defer mock.Close()

	mock.ExpectQuery("model_name = 'cred-'[\\s\\S]*LIMIT \\$2").
		WithArgs(pgxmock.AnyArg(), credentialSelfcheckCandidateScanLimit(credentialSelfcheckBatchSize)).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(11).AddRow(12))
	mock.ExpectQuery("SELECT EXISTS").
		WithArgs(pgxmock.AnyArg(), 11).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery("SELECT c.tenant_id").
		WithArgs(11).
		WillReturnError(errors.New("database unavailable"))

	pool := &selfcheckLockedPool{}
	w.connPool = pool
	w.stopCh = make(chan struct{})
	w.cycleOnce(context.Background())

	if pool.acquires != 1 {
		t.Fatalf("connection acquire attempts = %d, want 1 after pre-HTTP database error", pool.acquires)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestCycleOnceStopsBatchAfterGatewayAuthFailure(t *testing.T) {
	w, mock := newSelfcheckMock(t)
	defer mock.Close()

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_key"}}`))
	}))
	defer srv.Close()

	mock.ExpectQuery("model_name = 'cred-'[\\s\\S]*LIMIT \\$2").
		WithArgs(pgxmock.AnyArg(), credentialSelfcheckCandidateScanLimit(credentialSelfcheckBatchSize)).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(7).AddRow(8))
	mock.ExpectQuery("SELECT EXISTS").
		WithArgs(pgxmock.AnyArg(), 7).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	expectPickModelsThree(mock, 7)
	expectRunBookkeeping(mock, 7, "failed", false)

	pool := &selfcheckLockedPool{}
	w.connPool = pool
	w.baseURL = srv.URL
	w.client = srv.Client()
	w.stopCh = make(chan struct{})
	w.cycleOnce(context.Background())

	if hits != 1 {
		t.Fatalf("gateway saw %d requests, want 1 after gateway auth failure", hits)
	}
	if pool.acquires != 1 {
		t.Fatalf("connection acquire attempts = %d, want 1 after gateway auth failure", pool.acquires)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

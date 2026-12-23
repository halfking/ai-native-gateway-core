package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v4"
)

func TestComputeLedgerTotalsIdentity(t *testing.T) {
	// 期初 1000；窗口内充值 +500、调整 −120、消耗 −300；to 之后消耗 −80；
	// 当前钱包余额 = 1000+500-120-300-80 = 1000。
	got := computeLedgerTotals(-120+500-300, -80, 500, -120, -300, 1000)
	if got.OpeningBalance != 1000 {
		t.Fatalf("opening=%d want 1000", got.OpeningBalance)
	}
	if got.ClosingBalance != 1080 {
		t.Fatalf("closing=%d want 1080", got.ClosingBalance)
	}
	if got.ConsumeTotal != 300 {
		t.Fatalf("consume_total=%d want 300", got.ConsumeTotal)
	}
	if got.OtherTotal != 0 {
		t.Fatalf("other_total=%d want 0", got.OtherTotal)
	}
	sum := got.OpeningBalance + got.TopupTotal + got.AdjustTotal + got.OtherTotal - got.ConsumeTotal
	if sum != got.ClosingBalance {
		t.Fatalf("identity broken: %d != %d", sum, got.ClosingBalance)
	}
}

func TestComputeLedgerTotalsUntrackedHistoryFoldsIntoOpening(t *testing.T) {
	// 无任何历史流水，但钱包当前余额 300（旧数据直接改余额）：
	// 窗口内只有一笔 topup +50 ⇒ 期初应倒推为 250，期末 300。
	got := computeLedgerTotals(50, 0, 50, 0, 0, 300)
	if got.OpeningBalance != 250 || got.ClosingBalance != 300 {
		t.Fatalf("opening=%d closing=%d want 250/300", got.OpeningBalance, got.ClosingBalance)
	}
}

func TestParseLedgerRange(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	from, to, err := parseLedgerRange("2026-12-01", "2026-12-23", now)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !from.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("from=%v", from)
	}
	if !to.Equal(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("to=%v (date-only end must be inclusive)", to)
	}
	if _, _, err := parseLedgerRange("2026-12-23", "2026-12-01", now); err == nil {
		t.Fatal("to before from must be rejected")
	}
	if _, _, err := parseLedgerRange("bad", "", now); err == nil {
		t.Fatal("bad from must be rejected")
	}
}

func TestHandleLedgerReportRequiresTenant(t *testing.T) {
	h, _, _ := newOrgsTestFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/ledger/report", nil)
	rec := httptest.NewRecorder()
	h.handleLedgerReport(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400", rec.Code)
	}
}

func TestHandleLedgerReportRejectsInvalidOrgID(t *testing.T) {
	h, _, _ := newOrgsTestFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/ledger/report?tenant=acme&org_id=abc", nil)
	rec := httptest.NewRecorder()
	h.handleLedgerReport(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400", rec.Code)
	}
}

func TestHandleLedgerReportRejectsBadRange(t *testing.T) {
	h, _, _ := newOrgsTestFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/ledger/report?tenant=acme&from=2026-12-23&to=2026-12-01", nil)
	rec := httptest.NewRecorder()
	h.handleLedgerReport(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400", rec.Code)
	}
}

// TestUpdateOrgWalletTopupWritesLedger：org 余额 3000→3200 ⇒ topup +200 流水。
func TestUpdateOrgWalletTopupWritesLedger(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM organizations").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec("INSERT INTO org_credit_wallets").
		WithArgs(7, pgxmock.AnyArg(), pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 0"))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT tenant_id FROM organizations WHERE id = \\$1").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("acme"))
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\) FROM org_credit_wallets WHERE org_id = \\$1 FOR UPDATE").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"balance"}).AddRow(int64(3000)))
	mock.ExpectExec("UPDATE org_credit_wallets SET balance_credits = \\$2").
		WithArgs(7, int64(3200), int64(3000)).
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectExec("INSERT INTO credit_ledger_hot").
		WithArgs("acme", "topup", int64(200), int64(3200), "org_wallet", pgxmock.AnyArg(), "org_id:7", pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT.*COALESCE\\(w.balance_credits, 0\\)").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"balance", "limit", "policy"}).AddRow(int64(3200), nil, "warn"))

	req := superAdminReq(http.MethodPatch, "/api/admin/orgs/7/wallet", `{"balance_credits":3200}`)
	rec := httptest.NewRecorder()
	h.updateOrgWallet(rec, req, 7)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestUpdateOrgWalletDecreaseWritesAdjustLedger：org 余额 1500→1200 ⇒ adjust −300。
func TestUpdateOrgWalletDecreaseWritesAdjustLedger(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	mock.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM organizations").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec("INSERT INTO org_credit_wallets").
		WithArgs(7, pgxmock.AnyArg(), pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 0"))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT tenant_id FROM organizations WHERE id = \\$1").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("acme"))
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\) FROM org_credit_wallets WHERE org_id = \\$1 FOR UPDATE").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"balance"}).AddRow(int64(1500)))
	mock.ExpectExec("UPDATE org_credit_wallets SET balance_credits = \\$2").
		WithArgs(7, int64(1200), int64(1500)).
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectExec("INSERT INTO credit_ledger_hot").
		WithArgs("acme", "adjust", int64(-300), int64(1200), "org_wallet", pgxmock.AnyArg(), "org_id:7", pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT.*COALESCE\\(w.balance_credits, 0\\)").
		WithArgs(7).
		WillReturnRows(pgxmock.NewRows([]string{"balance", "limit", "policy"}).AddRow(int64(1200), nil, "warn"))

	req := superAdminReq(http.MethodPatch, "/api/admin/orgs/7/wallet", `{"balance_credits":1200}`)
	rec := httptest.NewRecorder()
	h.updateOrgWallet(rec, req, 7)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestUpdateUserWalletTopupWritesLedger：user 余额 500→700 ⇒ topup +200 流水。
func TestUpdateUserWalletTopupWritesLedger(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	mock.ExpectExec("INSERT INTO user_credit_wallets").
		WithArgs(42, pgxmock.AnyArg(), pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 0"))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT tenant_id FROM users WHERE id = \\$1").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("acme"))
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\) FROM user_credit_wallets WHERE user_id = \\$1 FOR UPDATE").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"balance"}).AddRow(int64(500)))
	mock.ExpectExec("UPDATE user_credit_wallets SET balance_credits = \\$2").
		WithArgs(42, int64(700), int64(500)).
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectExec("INSERT INTO credit_ledger_hot").
		WithArgs("acme", "topup", int64(200), int64(700), "user_wallet", pgxmock.AnyArg(), "user_id:42", pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\), credit_limit_credits").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"balance", "limit", "policy"}).AddRow(int64(700), nil, "warn"))

	req := superAdminReq(http.MethodPatch, "/api/users/42/wallet", `{"balance_credits":700}`)
	rec := httptest.NewRecorder()
	h.updateUserWallet(rec, req, 42)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestUpdateUserWalletDecreaseWritesAdjustLedger：user 余额 800→650 ⇒ adjust −150。
func TestUpdateUserWalletDecreaseWritesAdjustLedger(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	mock.ExpectExec("INSERT INTO user_credit_wallets").
		WithArgs(42, pgxmock.AnyArg(), pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 0"))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT tenant_id FROM users WHERE id = \\$1").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("acme"))
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\) FROM user_credit_wallets WHERE user_id = \\$1 FOR UPDATE").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"balance"}).AddRow(int64(800)))
	mock.ExpectExec("UPDATE user_credit_wallets SET balance_credits = \\$2").
		WithArgs(42, int64(650), int64(800)).
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectExec("INSERT INTO credit_ledger_hot").
		WithArgs("acme", "adjust", int64(-150), int64(650), "user_wallet", pgxmock.AnyArg(), "user_id:42", pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\), credit_limit_credits").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"balance", "limit", "policy"}).AddRow(int64(650), nil, "warn"))

	req := superAdminReq(http.MethodPatch, "/api/users/42/wallet", `{"balance_credits":650}`)
	rec := httptest.NewRecorder()
	h.updateUserWallet(rec, req, 42)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// TestUpdateUserWalletSameBalanceSkipsLedger：余额未变化不写流水。
func TestUpdateUserWalletSameBalanceSkipsLedger(t *testing.T) {
	h, mock, _ := newOrgsTestFixture(t)

	mock.ExpectExec("INSERT INTO user_credit_wallets").
		WithArgs(42, pgxmock.AnyArg(), pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 0"))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT tenant_id FROM users WHERE id = \\$1").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"tenant_id"}).AddRow("acme"))
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\) FROM user_credit_wallets WHERE user_id = \\$1 FOR UPDATE").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"balance"}).AddRow(int64(500)))
	mock.ExpectExec("UPDATE user_credit_wallets SET balance_credits = \\$2").
		WithArgs(42, int64(500), int64(500)).
		WillReturnResult(pgconn.NewCommandTag("UPDATE 1"))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT COALESCE\\(balance_credits, 0\\), credit_limit_credits").
		WithArgs(42).
		WillReturnRows(pgxmock.NewRows([]string{"balance", "limit", "policy"}).AddRow(int64(500), nil, "warn"))

	req := superAdminReq(http.MethodPatch, "/api/users/42/wallet", `{"balance_credits":500}`)
	rec := httptest.NewRecorder()
	h.updateUserWallet(rec, req, 42)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL shape mismatch: %v", err)
	}
}

// 确认 JSON 序列化字段名与前端契约一致（summary 字段摊平、不含 HTML 专用字段）。
func TestLedgerSummaryJSONShape(t *testing.T) {
	s := ledgerSummary{
		ledgerTotals: ledgerTotals{OpeningBalance: 10, ClosingBalance: 20, CurrentBalance: 20},
		RequestCount: 1,
		TotalTokens:  42,
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{`"opening_balance":10`, `"closing_balance":20`, `"request_count":1`, `"total_tokens":42`} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s in %s", want, text)
		}
	}
}

func TestCapLedgerRows(t *testing.T) {
	rows := make([]int, ledgerDetailLimit)
	got, trunc := capLedgerRows(rows)
	if len(got) != ledgerDetailLimit || trunc {
		t.Fatalf("at limit: len=%d trunc=%v", len(got), trunc)
	}
	rows = append(rows, 1)
	got, trunc = capLedgerRows(rows)
	if len(got) != ledgerDetailLimit || !trunc {
		t.Fatalf("over limit: len=%d trunc=%v", len(got), trunc)
	}
}

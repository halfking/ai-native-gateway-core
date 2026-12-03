package admin

// GET /api/my/profile（2026-12-02 用户综合信息轮）的判据测试。
//
// 判据两条：
//   ① 载荷三段俱全：钱包（user_credit_wallets 本人一行）+ 组织钱包 +
//     本人模型策略（活跃行）+ 近 30 天用量摘要 —— 四段任何一段被丢，
//     读数都谎报成零值 ⇒ 用 pgxmock 逐段钉住 SQL 形状与扫描列。
//   ② 无写路径：整个 handler 只有 Query/QueryRow ⇒ pgxmock 未登记任何
//     ExpectExec，若代码写库当场红（「用户自查只读」的牙齿）。

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
)

func errNoRowsForTest() error { return pgx.ErrNoRows }

func myProfileRequest(userID int, tenant, username, role string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/my/profile", nil)
	req = SetAuthContext(req, &AuthContext{
		UserID: userID, TenantID: tenant, Username: username, Role: role, IsJWT: true,
	})
	return req
}

func TestMyProfile_FullPayload(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{myProfileDB: mock}

	orgID := 5
	now := time.Now()

	// ① 用户行（display_name, org_id）
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT display_name, org_id FROM users WHERE id = $1`)).
		WithArgs(9).
		WillReturnRows(mock.NewRows([]string{"display_name", "org_id"}).AddRow("张三", int64(orgID)))
	// 组织名
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT name FROM organizations WHERE id = $1`)).
		WithArgs(orgID).
		WillReturnRows(mock.NewRows([]string{"name"}).AddRow("研发一组"))
	// ② 本人钱包
	mock.ExpectQuery(regexp.QuoteMeta(`
		SELECT balance_credits, credit_limit_credits, credit_policy, updated_at
		FROM user_credit_wallets WHERE user_id = $1
	`)).
		WithArgs(9).
		WillReturnRows(mock.NewRows([]string{"balance_credits", "credit_limit_credits", "credit_policy", "updated_at"}).
			AddRow(int64(1200), int64(5000), "warn", now))
	// ③ 组织钱包
	mock.ExpectQuery(regexp.QuoteMeta(`
			SELECT balance_credits, credit_limit_credits, credit_policy, updated_at
			FROM org_credit_wallets WHERE org_id = $1
		`)).
		WithArgs(orgID).
		WillReturnRows(mock.NewRows([]string{"balance_credits", "credit_limit_credits", "credit_policy", "updated_at"}).
			AddRow(int64(90000), nil, "block", now))
	// ④ 本人模型策略（两条活跃行）
	mock.ExpectQuery(regexp.QuoteMeta(`
		SELECT id, mode, canonical_name, COALESCE(reason, ''), updated_at
		FROM user_model_policies
		WHERE user_id = $1 AND deleted_at IS NULL
		ORDER BY id DESC
	`)).
		WithArgs(9).
		WillReturnRows(mock.NewRows([]string{"id", "mode", "canonical_name", "reason", "updated_at"}).
			AddRow(int64(2), "deny", "glm-5.3", "成本管控", now).
			AddRow(int64(1), "allow", "minimax-m3", "", now))
	// ⑤ 用量摘要
	mock.ExpectQuery(regexp.QuoteMeta(`
		SELECT COUNT(*), COALESCE(SUM(cost_amount), 0),
		       COALESCE(SUM(prompt_tokens), 0), COALESCE(SUM(completion_tokens), 0)
		FROM request_metrics
		WHERE tenant_id = $1
		  AND owner_user = $2
		  AND cost_currency = 'USD'
		  AND occurred_at >= NOW() - INTERVAL '30 days'`)).
		WithArgs("chenb", "zhangsan").
		WillReturnRows(mock.NewRows([]string{"count", "sum", "sum", "sum"}).
			AddRow(42, 1.25, int64(10000), int64(2000)))

	rec := httptest.NewRecorder()
	h.handleMyProfile(rec, myProfileRequest(9, "chenb", "zhangsan", RoleUser))

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// 三段载荷逐段在位。
	for _, frag := range []string{
		`"wallet":{`, `"balance_credits":1200`,
		`"org_wallet":{`, `"credit_policy":"block"`,
		`"model_policies":[{"id":2,"mode":"deny","canonical_name":"glm-5.3"`,
		`"request_count":42`, `"total_cost_usd":1.25`,
		`"read_only":true`,
		`"org_name":"研发一组"`,
	} {
		if !strings.Contains(body, frag) {
			t.Fatalf("响应缺少片段 %q：\n%s", frag, body)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

// 无任何配置的账号：钱包段 = null、策略段 = 空数组 —— 不造默认值、不谎报。
func TestMyProfile_EmptyAccount(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{myProfileDB: mock}

	// 用户行：org_id NULL
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT display_name, org_id FROM users WHERE id = $1`)).
		WithArgs(10).
		WillReturnRows(mock.NewRows([]string{"display_name", "org_id"}).AddRow("李四", nil))
	// 本人钱包：无行（ErrNoRows）⇒ wallet = null
	mock.ExpectQuery(regexp.QuoteMeta(`FROM user_credit_wallets WHERE user_id = $1`)).
		WithArgs(10).
		WillReturnError(errNoRowsForTest())
	// 用量摘要：0 行
	mock.ExpectQuery(regexp.QuoteMeta(`FROM request_metrics`)).
		WithArgs("chenb", "lisi").
		WillReturnRows(mock.NewRows([]string{"count", "sum", "sum", "sum"}).AddRow(0, 0.0, int64(0), int64(0)))

	rec := httptest.NewRecorder()
	h.handleMyProfile(rec, myProfileRequest(10, "chenb", "lisi", RoleUser))

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, frag := range []string{
		`"wallet":null`,
		// org_id 为 NULL ⇒ OrgWallet 未赋值 + omitempty ⇒ 键不存在（不是 null）。
		`"model_policies":[]`,
		`"request_count":0`,
	} {
		if !strings.Contains(body, frag) {
			t.Fatalf("响应缺少片段 %q：\n%s", frag, body)
		}
	}
	// org_id 为 NULL ⇒ 不查组织钱包（少一次 Query；pgxmock 未登记该期望，
	// 若代码多查了组织名/组织钱包会红）。
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

func TestMyProfile_PolicyIterationError(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{myProfileDB: mock}

	mock.ExpectQuery("SELECT display_name, org_id FROM users").
		WithArgs(10).
		WillReturnRows(mock.NewRows([]string{"display_name", "org_id"}).AddRow("李四", nil))
	mock.ExpectQuery("FROM user_credit_wallets").
		WithArgs(10).
		WillReturnError(pgx.ErrNoRows)
	mock.ExpectQuery("FROM user_model_policies").
		WithArgs(10).
		WillReturnRows(mock.NewRows([]string{"id", "mode", "canonical_name", "reason", "updated_at"}).
			AddRow(int64(1), "allow", "sample-model", "", time.Now()).
			RowError(0, errors.New("driver lost its cursor")))

	rec := httptest.NewRecorder()
	h.handleMyProfile(rec, myProfileRequest(10, "chenb", "lisi", RoleUser))

	if rec.Code != http.StatusInternalServerError ||
		!strings.Contains(rec.Body.String(), "read model policies") ||
		strings.Contains(rec.Body.String(), "driver lost its cursor") {
		t.Fatalf("unexpected response: %d %s", rec.Code, rec.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 用户行不存在（token 晚于行删除）⇒ 404。
func TestMyProfile_UserGone(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()
	h := &Handler{myProfileDB: mock}

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT display_name, org_id FROM users WHERE id = $1`)).
		WithArgs(11).
		WillReturnError(errNoRowsForTest())

	rec := httptest.NewRecorder()
	h.handleMyProfile(rec, myProfileRequest(11, "chenb", "wangwu", RoleUser))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("期望 404，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock 期望未满足：%v", err)
	}
}

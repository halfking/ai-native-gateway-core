package admin

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Temporary relations shadow the real tables on one isolated database connection.
func TestScopeHistoryPostgres(t *testing.T) {
	dsn := os.Getenv("SCOPE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires local SCOPE_TEST_DATABASE_URL")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") || !strings.HasSuffix(u.Path, "_test") {
		t.Fatal("local _test database required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") || (cfg.ConnConfig.Host != "localhost" && cfg.ConnConfig.Host != "127.0.0.1") {
		t.Fatal("local _test database required")
	}
	for _, fallback := range cfg.ConnConfig.Fallbacks {
		if fallback.Host != "localhost" && fallback.Host != "127.0.0.1" {
			t.Fatal("remote fallback not permitted")
		}
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{db: db}
	exec := func(q string) {
		t.Helper()
		if _, e := db.Exec(ctx, q); e != nil {
			t.Fatal(e)
		}
	}
	exec(`CREATE TEMP TABLE usage_facts AS SELECT * FROM public.usage_facts WITH NO DATA;
 CREATE TEMP TABLE stats_event_dedup(event_id text,occurred_at timestamptz);
 CREATE TEMP TABLE tenants(code text,name text); INSERT INTO tenants VALUES('t','Test');
 CREATE TEMP TABLE users(id bigint,tenant_id text,org_id bigint,username text,display_name text,enabled bool,role text,created_at timestamptz DEFAULT '-infinity');
 CREATE TEMP TABLE api_keys(id bigint,tenant_id text,owner_user text);
 CREATE TEMP TABLE organizations(id bigint,tenant_id text,code text,name text,description text,is_default bool,enabled bool,created_at timestamptz,updated_at timestamptz);
 CREATE TEMP TABLE request_metrics AS SELECT * FROM public.request_metrics WITH NO DATA;
 CREATE TEMP TABLE credit_ledger_with_current_month AS SELECT * FROM public.credit_ledger_with_current_month WITH NO DATA;
 CREATE TEMP TABLE org_credit_wallets(org_id bigint,tenant_id text,balance_credits bigint,credit_limit_credits bigint,credit_policy text);
 CREATE TEMP TABLE user_credit_wallets(user_id bigint,tenant_id text,balance_credits bigint,credit_limit_credits bigint,credit_policy text);
 CREATE TEMP TABLE tenant_credit_wallets(tenant_id text,balance_credits bigint);
 CREATE TEMP TABLE mcp_call_facts AS SELECT * FROM public.mcp_call_facts WITH NO DATA;
 INSERT INTO organizations(id,tenant_id,code,name,description,is_default,enabled,created_at,updated_at)
 VALUES(7,'t','orig','Original','',false,true,now(),now()),
        (8,'t','now','Current','',false,true,now(),now());
 INSERT INTO users VALUES(9,'t',8,'alice','Alice',true,'user');
 INSERT INTO api_keys VALUES(15,'t','alice');
 INSERT INTO usage_facts(event_id,fact_id,request_id,revision,occurred_at,tenant_id,api_key_id,status,credits_charged,total_tokens,raw_model_name)
 VALUES ('eve',31,'req1',1,'2026-10-15 10:01Z','t',15,'failure',0,40,'test'),
 ('eve',32,'req1',2,'2026-10-15 10:01Z','t',15,'success',25,100,'test'),
 ('other',33,'req2',1,'2026-10-15 11:00Z','t',15,'success',10,30,'test');
 UPDATE pg_temp.usage_facts SET prompt_tokens=1,completion_tokens=2,cache_read_tokens=0,cache_write_tokens=0,cost_amount=0;
 INSERT INTO stats_event_dedup SELECT DISTINCT event_id,occurred_at FROM usage_facts;
 INSERT INTO request_metrics(tenant_id,org_id,fact_request_id,source_fact_id,api_key_owner_user,session_id,occurred_at)
 SELECT 't','7',request_id,fact_id,'alice',CASE WHEN event_id='eve' THEN 's1' ELSE 's2' END,occurred_at FROM usage_facts;
 INSERT INTO tenant_credit_wallets VALUES('t',65);
 INSERT INTO credit_ledger_with_current_month(id,tenant_id,entry_type,amount,balance_after,ref_type,ref_id,created_at,pool,source_arm)
 VALUES (1,'t','consume',-15,85,'request','req1','2026-10-15 10:01Z','purchased','hot'),
 (1,'t','consume',-15,85,'request','req1','2026-10-15 10:01Z','purchased','partition'),
 (2,'t','consume',-10,0,'request','req1','2026-10-15 10:01Z','subscription_quota','hot'),
 (3,'t','consume',-10,75,'request','req2','2026-10-15 11:00Z','granted','hot'),
 (4,'t','consume',-10,65,'request','later','2026-10-17 11:00Z','purchased','hot');`)
	request := func(t *testing.T, q string, stats bool) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/?start=2026-10-15&end=2026-10-15&"+q, nil)
		r = SetAuthContext(r, &AuthContext{Role: "super_admin"})
		w := httptest.NewRecorder()
		if stats {
			h.handleUsageStats(w, r)
		} else {
			h.handleScopeReport(w, r)
		}
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	t.Run("historic attribution", func(t *testing.T) {
		for _, q := range []string{"scope=org&org_id=7", "scope=user&user_id=9", "scope=tenant&tenant_id=t"} {
			var stats UsageStats
			if err := json.Unmarshal([]byte(request(t, q, true)), &stats); err != nil || stats.TotalRequests != 2 || stats.ConsumedCredits != 35 {
				t.Errorf("%s got %+v err=%v", q, stats, err)
			}
		}
		if got := request(t, "scope=org&org_id=8", true); !strings.Contains(got, `"total_requests":0`) {
			t.Error(got)
		}
	})

	t.Run("reused names never transfer history or combine MCP drilldowns", func(t *testing.T) {
		exec(`UPDATE pg_temp.users SET id=10, created_at='2026-10-16' WHERE id=9;
 INSERT INTO credit_ledger_with_current_month(id,tenant_id,entry_type,amount,ref_type,ref_id,created_at,pool,note)
 VALUES(73,'t','consume',-25,'request','req1','2026-10-15 10:01Z','user_wallet','user_id:9');
 INSERT INTO mcp_call_facts(tenant_id,user_id,org_id,username,service,outcome,occurred_at)
 VALUES('t',9,7,'alice','catalog','allowed','2026-10-15 10:01Z'),
 ('t',10,7,'alice','catalog','denied','2026-10-15 11:01Z')`)
		defer exec(`UPDATE pg_temp.users SET id=9,created_at='-infinity' WHERE id=10;
 DELETE FROM pg_temp.credit_ledger_with_current_month WHERE id=73; DELETE FROM pg_temp.mcp_call_facts`)
		if got := request(t, "scope=user&user_id=10&table=requests", false); strings.Contains(got, "req1") || strings.Contains(got, "req2") {
			t.Errorf("inherited history: %s", got)
		}
		if got := request(t, "scope=tenant&tenant_id=t&member_id=9&member=alice&table=requests", false); !strings.Contains(got, "req1") || strings.Contains(got, "req2") {
			t.Errorf("posted account: %s", got)
		}
		if got := request(t, "scope=tenant&tenant_id=t&member_id=9&member=alice&table=calls", false); !strings.Contains(got, "allowed") || strings.Contains(got, "denied") {
			t.Errorf("MCP drilldown: %s", got)
		}
	})
	t.Run("provider costs are private to platform operations", func(t *testing.T) {
		for _, tc := range []struct {
			role, tenant string
			show         bool
		}{{"super_admin", "default", true}, {"super_admin", "t", false}, {"tenant_admin", "t", false}} {
			req := httptest.NewRequest("GET", "/?scope=tenant&tenant_id=t&start=2026-10-15&end=2026-10-15&table=requests", nil)
			w := httptest.NewRecorder()
			h.handleScopeReport(w, SetAuthContext(req, &AuthContext{Role: tc.role, TenantID: tc.tenant}))
			var tab scopeTable
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &tab) != nil || len(tab.Rows) == 0 {
				t.Fatal(w.Body.String())
			}
			for i, c := range tab.Columns {
				if (c == "cost" || c == "currency") && !tc.show {
					t.Errorf("unexpected %s for %v, value %v", c, tc, tab.Rows[0][i])
				}
			}
			if tc.show && !strings.Contains(w.Body.String(), `"cost"`) {
				t.Error("platform cost missing")
			}
		}
	})
	t.Run("model policy rejections are distinct from provider failures", func(t *testing.T) {
		exec(`UPDATE pg_temp.usage_facts SET status='failure',error_kind='model_forbidden' WHERE request_id='req2'`)
		defer exec(`UPDATE pg_temp.usage_facts SET status='success',error_kind=NULL WHERE request_id='req2'`)
		got := request(t, "scope=org&org_id=7&table=models", false)
		if !strings.Contains(got, `"alice",2,1,0,1,130,35`) {
			t.Error(got)
		}
	})
	t.Run("session detail", func(t *testing.T) {
		got := request(t, "scope=org&org_id=7&table=requests&member=alice&session=s1", false)
		if strings.Contains(got, "req2") || strings.Count(got, "req1") != 1 {
			t.Error(got)
		}
	})
	t.Run("members include empty organizations", func(t *testing.T) {
		got := request(t, "scope=org&org_id=7&table=members", false)
		if !strings.Contains(got, "Original") || strings.Contains(got, "alice") {
			t.Error(got)
		}
	})
	t.Run("subscription and rollover", func(t *testing.T) {
		s := reportScope{Scope: "tenant", Tenant: "t"}
		start := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
		args := []any{start, start.Add(24 * time.Hour), "t", "", int64(0), "UTC", "", ""}
		tab, err := h.loadScopeTable(ctx, s, "reconcile", "requests", args)
		b, _ := json.Marshal(tab.Rows)
		if err != nil || string(b) != `[["2026-10-15",2,100,0,0,25,10,35,35,0,75]]` {
			t.Errorf("tab=%s err=%v", b, err)
		}
	})
	t.Run("legacy ledger agreement", func(t *testing.T) {
		for _, tc := range []struct {
			filter                               string
			requests, opening, consumed, closing int64
			entries                              int
		}{
			{"", 2, 100, 25, 75, 3}, {"&org_id=7", 2, 0, 0, 0, 0}, {"&org_id=8", 0, 0, 0, 0, 0}, {"&user_id=9", 2, 0, 0, 0, 0},
		} {
			req := httptest.NewRequest("GET", "/api/admin/ledger/report?tenant=t&from=2026-10-15&to=2026-10-15"+tc.filter, nil)
			w := httptest.NewRecorder()
			h.handleLedgerReport(w, SetAuthContext(req, &AuthContext{Role: "super_admin"}))
			var report ledgerReportResponse
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil {
				t.Errorf("%s got %d %s", tc.filter, w.Code, w.Body.String())
				continue
			}
			summary := report.Summary
			if summary.RequestCount != tc.requests || int64(len(report.Requests)) != tc.requests || summary.OpeningBalance == nil || *summary.OpeningBalance != tc.opening ||
				summary.ConsumeTotal != tc.consumed || summary.ClosingBalance == nil || *summary.ClosingBalance != tc.closing || len(report.Entries) != tc.entries {
				t.Errorf("%s got summary=%+v requests=%d entries=%d", tc.filter, summary, len(report.Requests), len(report.Entries))
			}
		}
	})
	exec(`INSERT INTO user_credit_wallets VALUES(9,'t',175,NULL,'warn');
 INSERT INTO credit_ledger_with_current_month(id,tenant_id,entry_type,amount,balance_after,ref_type,ref_id,created_at,pool,note,detail)
 VALUES (9,'t','consume',-10,90,'request','old-secrets','2026-10-15 10:01Z','user_wallet','user_id:9','{}'),
 (10,'t','consume',-10,90,'request','old-secrets','2026-10-15 10:01Z','org_wallet','org_id:7','{}'),
 (11,'t','consume',-5,85,'request','in-scope','2026-10-15 12:01Z','user_wallet','user_id:9','{}'),
 (12,'t','consume',-5,85,'request','in-scope','2026-10-15 12:01Z','org_wallet','org_id:8','{}'),
 (13,'t','topup',20,105,'wallet_topup','in-topup','2026-10-15 12:02Z','user_wallet','user_id:9','{"org_id":8,"before":85,"after":105}'),
 (14,'t','topup',50,155,'wallet_topup','out-topup','2026-10-15 12:03Z','user_wallet','user_id:9','{"org_id":7,"before":105,"after":155}'),
 (15,'t','topup',20,175,'wallet_topup','unknown','2026-10-15 12:04Z','user_wallet','user_id:9','{}')`)
	t.Run("after transfer org administrators never see previous org references", func(t *testing.T) {
		s := reportScope{Scope: "user", Tenant: "t", UserID: 9, OrgID: 8}
		start := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
		for _, kind := range []string{"ledger", "reconcile"} {
			tab, err := h.loadScopeTable(ctx, s, kind, "requests", []any{start, start.Add(24 * time.Hour), "t", "8", int64(9), "UTC", "", ""})
			if err != nil {
				t.Fatal(err)
			}
			if kind == "ledger" {
				if len(tab.Rows) != 2 || tab.Rows[0][6] != "in-topup" || tab.Rows[1][6] != "in-scope" || tab.Rows[0][4] != nil {
					t.Errorf("exposed old ledger: %v", tab.Rows)
				}
			} else if len(tab.Rows) != 1 || tab.Rows[0][2] != nil || tab.Rows[0][3] != int64(20) || tab.Rows[0][5] != int64(5) || tab.Rows[0][10] != nil {
				t.Errorf("wrong statement: %v", tab.Rows)
			}
		}
	})
	t.Run("legacy child summary and drilldown share historical assignments and currency", func(t *testing.T) {
		exec(`UPDATE pg_temp.usage_facts SET cost_amount=.9,cost_currency='CNY' WHERE request_id='req1'`)
		for _, tc := range []struct {
			org                      string
			requests, consume, topup int64
		}{{"7", 2, 10, 50}, {"8", 0, 5, 20}} {
			for _, suffix := range []string{"", "&user_id=9"} {
				req := httptest.NewRequest("GET", "/?tenant=t&from=2026-10-15&to=2026-10-15&org_id="+tc.org+suffix, nil)
				w := httptest.NewRecorder()
				h.handleLedgerReport(w, SetAuthContext(req, &AuthContext{Role: "super_admin", TenantID: "default"}))
				var resp ledgerReportResponse
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
					t.Errorf("org=%s %s: %s", tc.org, suffix, w.Body.String())
					continue
				}
				summary := resp.Summary
				if suffix == "" {
					if len(resp.Children) != 1 || resp.Children[0].ID != 9 {
						t.Errorf("missing historical child %s: %+v", tc.org, resp.Children)
						continue
					}
					summary = resp.Children[0].ledgerSummary
				} else if len(resp.Entries) != 2 {
					t.Errorf("mismatched org entries %s: %+v", tc.org, resp.Entries)
				}
				if summary.RequestCount != tc.requests || summary.ConsumeTotal != tc.consume || summary.TopupTotal != tc.topup || summary.OtherTotal != 0 {
					t.Errorf("org=%s %s: %+v", tc.org, suffix, summary)
				}
				for _, field := range []string{"opening_balance", "closing_balance", "current_balance"} {
					if !strings.Contains(w.Body.String(), `"`+field+`":null`) {
						t.Errorf("org=%s %s exposes %s", tc.org, suffix, field)
					}
				}
				if suffix != "" && (strings.Count(w.Body.String(), `"balance_after":null`) != 2 || strings.Contains(w.Body.String(), `"before":`) || strings.Contains(w.Body.String(), `"after":`)) {
					t.Errorf("org=%s exposes global balance in user entries", tc.org)
				}
				if tc.org == "7" && (!strings.Contains(w.Body.String(), `"cost_currency":"CNY"`) || strings.Contains(w.Body.String(), `"cost_usd":0.9`)) {
					t.Error("CNY was labeled as USD")
				}
			}
		}
	})
	ledger := func(t *testing.T, filter string) ledgerReportResponse {
		t.Helper()
		req := httptest.NewRequest("GET", "/?tenant=t&from=2026-10-15&to=2026-10-15"+filter, nil)
		w := httptest.NewRecorder()
		h.handleLedgerReport(w, SetAuthContext(req, &AuthContext{Role: "super_admin", TenantID: "default"}))
		var resp ledgerReportResponse
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
			t.Fatalf("%s: %d %s", filter, w.Code, w.Body.String())
		}
		return resp
	}
	t.Run("unfiltered user retains whole wallet across transfers", func(t *testing.T) {
		r := ledger(t, "&user_id=9")
		s := r.Summary
		if s.OpeningBalance == nil || *s.OpeningBalance != 100 || s.ClosingBalance == nil || *s.ClosingBalance != 175 ||
			s.CurrentBalance == nil || *s.CurrentBalance != 175 || s.TopupTotal != 90 || s.ConsumeTotal != 15 || s.OtherTotal != 0 ||
			len(r.Entries) != 5 || r.Entries[0].BalanceAfter == nil || *r.Entries[0].BalanceAfter != 175 {
			t.Fatalf("unexpected user wallet: %+v, %d entries", s, len(r.Entries))
		}
	})
	t.Run("org child and drilldown require wallet attribution outside the window", func(t *testing.T) {
		exec(`INSERT INTO users VALUES (77,'t',8,'carol','Carol',true,'user');
 INSERT INTO user_credit_wallets VALUES (77,'t',137,NULL,'warn');
 INSERT INTO credit_ledger_with_current_month(id,tenant_id,entry_type,amount,balance_after,ref_type,ref_id,created_at,pool,note,detail)
 VALUES (84,'t','topup',50,150,'wallet_topup','topup','2026-10-15 09:00Z','user_wallet','user_id:77','{"org_id":8}'),
        (85,'t','expire',-3,147,'expiry','expire','2026-10-15 10:00Z','user_wallet','user_id:77','{"org_id":8}'),
        (86,'t','adjust',-10,137,'wallet_patch','later','2026-10-16 09:00Z','user_wallet','user_id:77','{"org_id":8}')`)
		check := func(visible bool) {
			t.Helper()
			org := ledger(t, "&org_id=8")
			user := ledger(t, "&org_id=8&user_id=77")
			if len(org.Children) != 2 || org.Children[1].ID != 77 || len(user.Entries) != 2 {
				t.Fatalf("unexpected child rows or entries: %v, %v", org.Children, user.Entries)
			}
			for _, s := range []ledgerSummary{org.Children[1].ledgerSummary, user.Summary} {
				if s.TopupTotal != 50 || s.OtherTotal != -3 || s.AdjustTotal != 0 {
					t.Errorf("incorrect assigned movements: %+v", s)
				}
				if visible {
					if s.OpeningBalance == nil || *s.OpeningBalance != 100 || s.ClosingBalance == nil || *s.ClosingBalance != 147 || s.CurrentBalance == nil || *s.CurrentBalance != 137 {
						t.Errorf("expected whole wallet with future adjustment: %+v", s)
					}
				} else if s.OpeningBalance != nil || s.ClosingBalance != nil || s.CurrentBalance != nil {
					t.Errorf("exposed wallet belonging to more than one organization: %+v", s)
				}
			}
			if (user.Entries[0].BalanceAfter != nil) != visible {
				t.Errorf("balance visibility did not match summary: %+v", user.Entries[0])
			}
		}
		check(true)
		exec(`UPDATE pg_temp.credit_ledger_with_current_month SET detail='{"org_id":7}' WHERE id=86`)
		check(false)
		exec(`UPDATE pg_temp.credit_ledger_with_current_month SET created_at='2026-10-14 09:00Z' WHERE id=86`)
		check(false)
		exec(`UPDATE pg_temp.credit_ledger_with_current_month SET detail='{}' WHERE id=86`)
		check(false)
	})
	t.Run("missing projection uses posted org and does not reveal it to a new org", func(t *testing.T) {
		exec(`INSERT INTO credit_ledger_with_current_month(id,tenant_id,entry_type,amount,balance_after,ref_type,ref_id,created_at,pool,note,detail)
 VALUES(70,'t','consume',-10,95,'request','req2','2026-10-15 11:01Z','org_wallet','org_id:7','{}');
 DELETE FROM pg_temp.request_metrics WHERE fact_request_id='req2';`)
		if got := request(t, "scope=org&org_id=8&table=requests", false); strings.Contains(got, "req2") {
			t.Error(got)
		}
		if got := request(t, "scope=org&org_id=7&table=requests", false); !strings.Contains(got, "req2") {
			t.Error(got)
		}
	})
	t.Run("drill down has the same request and posting cutoff", func(t *testing.T) {
		exec(`INSERT INTO usage_facts(event_id,fact_id,request_id,revision,occurred_at,tenant_id,api_key_id,status,credits_charged,total_tokens,raw_model_name)
 VALUES('late',34,'late-req',1,'2026-10-15 23:59:59Z','t',15,'success',10,30,'test');
 INSERT INTO stats_event_dedup VALUES ('late','2026-10-15 23:59:59Z');
 INSERT INTO request_metrics(tenant_id,org_id,fact_request_id,source_fact_id,api_key_owner_user,session_id,occurred_at)
 VALUES('t','8','late-req',34,'alice','s1','2026-10-15 23:59:59Z');
 INSERT INTO credit_ledger_with_current_month(id,tenant_id,entry_type,amount,balance_after,ref_type,ref_id,created_at,pool,note,detail)
 VALUES(71,'t','consume',-10,95,'request','late-req','2026-10-16 00:00:01Z','org_wallet','org_id:8','{}');`)
		s := reportScope{Scope: "org", Tenant: "t", OrgID: 8, Session: "s1"}
		start := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
		tab, err := h.loadScopeTable(ctx, s, "requests", "requests", []any{start, start.Add(24 * time.Hour), "t", "8", int64(0), "UTC", "", ""})
		if err != nil || len(tab.Rows) != 1 || tab.Rows[0][9] != int64(0) || tab.Rows[0][10] != int64(10) {
			t.Errorf("late charge %v %v", tab.Rows, err)
		}
	})
}

package maas

// 三级配额制（租户→组织→用户）组织/用户级预检判据（2026-11-27）。
//
// 数据库判据走既有 TEST_DATABASE_URL 通道（同 balance_precheck_test.go）；
// **调用点判据（gate-with-call-site 纪律）不依赖数据库**：四面入口必须真实
// 调用 PreCheckOrgAndUserForOwner / tieredBalanceGate——team_budget_gate
// 「写好零调用点至今」的教训 ⇒ 调用点缺失判据当场红。

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupTestOrgUser 建组织 + 用户 + 对应钱包，返回 (orgID, userID)。
func setupTestOrgUser(t *testing.T, pool *pgxpool.Pool, orgBalance, orgLimit int64, orgPolicy string, userBalance, userLimit int64, userPolicy string) (int, int) {
	t.Helper()
	ctx := context.Background()
	suffix := time.Now().UnixNano()

	var tenantID string
	err := pool.QueryRow(ctx, `
		INSERT INTO tenants (code, name) VALUES ($1, $1)
		ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name
		RETURNING code
	`, fmt.Sprintf("tiered-test-%d", suffix)).Scan(&tenantID)
	require.NoError(t, err)

	var orgID int
	err = pool.QueryRow(ctx, `
		INSERT INTO organizations (tenant_id, code, name)
		VALUES ($1, $2, $2) RETURNING id
	`, tenantID, fmt.Sprintf("org-%d", suffix)).Scan(&orgID)
	require.NoError(t, err)

	var userID int
	err = pool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, password_hash, org_id)
		VALUES ($1, $2, 'x', $3) RETURNING id
	`, tenantID, fmt.Sprintf("tiered-user-%d", suffix), orgID).Scan(&userID)
	require.NoError(t, err)

	if orgBalance != 0 || orgLimit != 0 || orgPolicy != "" {
		_, err = pool.Exec(ctx, `
			INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
			VALUES ($1, $2, $3, NULLIF($4, 0), $5)
		`, orgID, tenantID, orgBalance, orgLimit, orgPolicy)
		require.NoError(t, err)
	}
	if userBalance != 0 || userLimit != 0 || userPolicy != "" {
		_, err = pool.Exec(ctx, `
			INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
			VALUES ($1, $2, $3, NULLIF($4, 0), $5)
		`, userID, tenantID, userBalance, userLimit, userPolicy)
		require.NoError(t, err)
	}

	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM user_credit_wallets WHERE user_id = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM org_credit_wallets WHERE org_id = $1`, orgID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, orgID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenants WHERE code = $1`, tenantID)
	})
	return orgID, userID
}

// TestPreCheckWalletBalance_OrgBlockOverLimit：org 余额负、超信用额度 ⇒ block。
func TestPreCheckWalletBalance_OrgBlockOverLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestDB(t)
	svc := &Service{pool: pool}
	orgID, _ := setupTestOrgUser(t, pool, -2000, 1000, "warn", 0, 0, "")

	d, err := svc.PreCheckWalletBalance(context.Background(), PrecheckScopeOrg, orgID, 100)
	require.NoError(t, err)
	assert.False(t, d.Allow, "org over credit limit must block")
	assert.Equal(t, "block", d.Policy)
}

// TestPreCheckWalletBalance_UserBlockPolicy：user 余额负但在额度内、policy=block ⇒ block。
func TestPreCheckWalletBalance_UserBlockPolicy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestDB(t)
	svc := &Service{pool: pool}
	_, userID := setupTestOrgUser(t, pool, 0, 0, "", -500, 1000, "block")

	d, err := svc.PreCheckWalletBalance(context.Background(), PrecheckScopeUser, userID, 100)
	require.NoError(t, err)
	assert.False(t, d.Allow, "user negative balance with policy=block must block even within credit line")
	assert.Equal(t, "block", d.Policy)
}

// TestPreCheckWalletBalance_NullLimitUnlimited：credit_limit NULL ⇒ 不限制（负债也放行 warn）。
func TestPreCheckWalletBalance_NullLimitUnlimited(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestDB(t)
	svc := &Service{pool: pool}
	_, userID := setupTestOrgUser(t, pool, 0, 0, "", -99999, 0, "warn")

	d, err := svc.PreCheckWalletBalance(context.Background(), PrecheckScopeUser, userID, 100)
	require.NoError(t, err)
	assert.True(t, d.Allow, "NULL credit_limit = unlimited ⇒ negative balance allowed in warn mode")
	assert.Equal(t, "warn", d.Policy)
}

// TestPreCheckWalletBalance_NoWalletRowSkips：无钱包行 = 该层不限 ⇒ 放行 skipped/warn。
func TestPreCheckWalletBalance_NoWalletRowSkips(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestDB(t)
	svc := &Service{pool: pool}
	orgID, _ := setupTestOrgUser(t, pool, 0, 0, "", 0, 0, "")

	d, err := svc.PreCheckWalletBalance(context.Background(), PrecheckScopeOrg, orgID, 100)
	require.NoError(t, err)
	assert.True(t, d.Allow, "no wallet row = no org-level limit ⇒ allow")
}

// TestPreCheckOrgAndUserForOwner_OrgBlocksFirst：两级都 block 时返回第一级（org）。
func TestPreCheckOrgAndUserForOwner_OrgBlocksFirst(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestDB(t)
	svc := &Service{pool: pool}
	suffix := time.Now().UnixNano()

	var tenantID string
	err := pool.QueryRow(context.Background(), `
		INSERT INTO tenants (code, name) VALUES ($1, $1)
		ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name
		RETURNING code
	`, fmt.Sprintf("tiered-both-%d", suffix)).Scan(&tenantID)
	require.NoError(t, err)
	var orgID, userID int
	err = pool.QueryRow(context.Background(), `
		INSERT INTO organizations (tenant_id, code, name) VALUES ($1, $2, $2) RETURNING id
	`, tenantID, fmt.Sprintf("org-both-%d", suffix)).Scan(&orgID)
	require.NoError(t, err)
	err = pool.QueryRow(context.Background(), `
		INSERT INTO users (tenant_id, username, password_hash, org_id)
		VALUES ($1, $2, 'x', $3) RETURNING id
	`, tenantID, fmt.Sprintf("u-both-%d", suffix), orgID).Scan(&userID)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), `
		INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, $2, -5000, 100, 'warn')`, orgID, tenantID)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), `
		INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, $2, -500, 100, 'block')`, userID, tenantID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM user_credit_wallets WHERE user_id=$1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM org_credit_wallets WHERE org_id=$1`, orgID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id=$1`, orgID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenants WHERE code=$1`, tenantID)
	})

	blocked, err := svc.PreCheckOrgAndUserForOwner(context.Background(), fmt.Sprintf("u-both-%d", suffix), 100)
	require.NoError(t, err)
	require.NotNil(t, blocked, "org over-limit must block")
	assert.False(t, blocked.Allow)
	// 第一级（org）命中：org 余额 -5000 / 限 100 ⇒ over credit limit 语义。
	assert.Contains(t, blocked.Reason, "over credit limit")
}

// A legacy owner may lack an organization. Current public.users has a
// trigger that forbids creating such a row, so use the session-local fixture.
func TestPreCheckOrgAndUserForOwner_UserWithoutOrgSkips(t *testing.T) {
	svc := quotaTestService(t)
	ctx := context.Background()
	_, err := svc.pool.Exec(ctx, `UPDATE users SET org_id=NULL WHERE id=17;
        DELETE FROM user_credit_wallets WHERE user_id=17;
        UPDATE org_credit_wallets SET balance_credits=-1000`)
	require.NoError(t, err)
	decision, err := svc.PreCheckOrgAndUserForOwner(ctx, "ada", 100)
	require.NoError(t, err)
	require.Nil(t, decision, "missing org and user wallet must not block")
	_, err = svc.pool.Exec(ctx, `INSERT INTO user_credit_wallets(user_id,tenant_id,balance_credits,credit_limit_credits,credit_policy) VALUES(17,'sample',0,0,'block')`)
	require.NoError(t, err)
	decision, err = svc.PreCheckOrgAndUserForOwner(ctx, "ada", 100)
	require.NoError(t, err)
	require.NotNil(t, decision)
	require.False(t, decision.Allow, "user wallet is still enforced without an org")
	waitForQuotaLogs(t, svc, 1)
}

// TestPreCheckOrgAndUserForOwner_UnknownOwnerSkips：owner 不在 users 表 ⇒ fail-open。
func TestPreCheckOrgAndUserForOwner_UnknownOwnerSkips(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestDB(t)
	svc := &Service{pool: pool}
	blocked, err := svc.PreCheckOrgAndUserForOwner(context.Background(), "nonexistent-owner-xyz", 100)
	require.NoError(t, err)
	assert.Nil(t, blocked)
}

// ─────────────────────────────────────────────────────────────
// 调用点判据（不依赖数据库）：四面入口必须真实调用 tiered gate。
// team_budget_gate 教训：写了判定体但零调用点 ⇒ 门静默失效。
// ─────────────────────────────────────────────────────────────

// TestTieredBalanceGateHasCallSites：四个数据面入口文件必须各自调用
// PreCheckOrgAndUserForOwner（chat/messages/responses 经 maasSvc，
// audio 经 tieredBalanceGate）。调用点缺失 ⇒ 本判据当场红。
func TestTieredBalanceGateHasCallSites(t *testing.T) {
	expectations := []struct {
		file    string
		mustHit []string
	}{
		{"handler.go", []string{"PreCheckOrgAndUserForOwner"}},                            // chat 面
		{"messages.go", []string{"PreCheckOrgAndUserForOwner"}},                           // /v1/messages
		{"responses.go", []string{"PreCheckOrgAndUserForOwner"}},                          // /v1/responses
		{"audio_service.go", []string{"tieredBalanceGate", "PreCheckOrgAndUserForOwner"}}, // 音频面
	}
	for _, e := range expectations {
		src, err := os.ReadFile("../domains/streaming/" + e.file)
		require.NoError(t, err, "read streaming surface source")
		for _, hit := range e.mustHit {
			assert.True(t, strings.Contains(string(src), hit),
				"%s must reference %s (tiered gate call site missing ⇒ gate silently dead)",
				e.file, hit)
		}
	}
}

// TestAudioSetMaasWiresTieredGate：SetMaas 对满足 audioTieredBalanceGate 的
// concrete Service 必须接入 tieredBalanceGate；对不满足的桩必须保持 nil。
// （实现在 domains/streaming/tiered_gate_wiring_test.go —— AudioService 在那边。）

// TestPreCheckOrgAndUserForOwnerWithRequest_LogsRequestIDAndUnlimitedSentinel
// 2026-12-16 核实修复（缺口 #12）：org/user 预检日志 request_id 必须透传
// （原实现恒空串）；credit_limit NULL（不限额）写约定值 -1，不写 MaxInt64。
func TestPreCheckOrgAndUserForOwnerWithRequest_LogsRequestIDAndUnlimitedSentinel(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestDB(t)
	svc := &Service{pool: pool}
	ctx := context.Background()
	suffix := time.Now().UnixNano()

	tenantID := fmt.Sprintf("tiered-log-%d", suffix)
	username := fmt.Sprintf("u-log-%d", suffix)
	_, err := pool.Exec(ctx, `INSERT INTO tenants (code, name) VALUES ($1, $1)`, tenantID)
	require.NoError(t, err)
	var orgID int
	err = pool.QueryRow(ctx, `
		INSERT INTO organizations (tenant_id, code, name) VALUES ($1, $2, $2) RETURNING id
	`, tenantID, fmt.Sprintf("org-log-%d", suffix)).Scan(&orgID)
	require.NoError(t, err)
	var userID int
	err = pool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, password_hash, org_id)
		VALUES ($1, $2, 'x', $3) RETURNING id
	`, tenantID, username, orgID).Scan(&userID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, $2, -99999, NULL, 'warn')`, orgID, tenantID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO user_credit_wallets (user_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, $2, -99999, NULL, 'warn')`, userID, tenantID)
	require.NoError(t, err)

	requestID := fmt.Sprintf("req-precheck-log-%d", suffix)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM billing_precheck_log WHERE request_id = $1`, requestID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM user_credit_wallets WHERE user_id = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM org_credit_wallets WHERE org_id = $1`, orgID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, orgID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenants WHERE code = $1`, tenantID)
	})

	blocked, err := svc.PreCheckOrgAndUserForOwnerAfterTenant(ctx, tenantID, username, requestID, 100)
	require.NoError(t, err)
	require.Nil(t, blocked, "unlimited wallets must allow")

	// 日志异步写入：轮询等待 org / user 两行落库。
	var count int
	require.Eventually(t, func() bool {
		err := pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM billing_precheck_log WHERE request_id = $1
		`, requestID).Scan(&count)
		return err == nil && count == 2
	}, 3*time.Second, 50*time.Millisecond, "org/user precheck logs must carry request_id")

	var limit int64
	err = pool.QueryRow(ctx, `
		SELECT credit_limit_credits FROM billing_precheck_log
		WHERE request_id = $1 LIMIT 1
	`, requestID).Scan(&limit)
	require.NoError(t, err)
	assert.Equal(t, int64(-1), limit, "unlimited credit_limit must be logged as -1 sentinel")
}

// TestPreCheckOrgAndUserForOwnerWithRequest_DoesNotResolveOtherTenant
// 2026-12-16 核实修复（缺口 #12）：owner 解析必须按 tenantID 收窄；
// 同名用户属于别的租户时不得拿别的租户的钱包做预检。
func TestPreCheckOrgAndUserForOwnerWithRequest_DoesNotResolveOtherTenant(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestDB(t)
	svc := &Service{pool: pool}
	ctx := context.Background()
	suffix := time.Now().UnixNano()

	tenantA := fmt.Sprintf("tiered-a-%d", suffix)
	tenantB := fmt.Sprintf("tiered-b-%d", suffix)
	username := fmt.Sprintf("u-scope-%d", suffix)
	_, err := pool.Exec(ctx, `INSERT INTO tenants (code, name) VALUES ($1, $1), ($2, $2)`, tenantA, tenantB)
	require.NoError(t, err)
	var orgID, userID int
	err = pool.QueryRow(ctx, `
		INSERT INTO organizations (tenant_id, code, name) VALUES ($1, $2, $2) RETURNING id
	`, tenantA, fmt.Sprintf("org-a-%d", suffix)).Scan(&orgID)
	require.NoError(t, err)
	err = pool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, username, password_hash, org_id)
		VALUES ($1, $2, 'x', $3) RETURNING id
	`, tenantA, username, orgID).Scan(&userID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, credit_limit_credits, credit_policy)
		VALUES ($1, $2, -5000, 100, 'block')`, orgID, tenantA)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM billing_precheck_log WHERE tenant_id IN ($1, $2)`,
			fmt.Sprintf("org:%d", orgID), fmt.Sprintf("user:%d", userID))
		_, _ = pool.Exec(context.Background(), `DELETE FROM user_credit_wallets WHERE user_id = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM org_credit_wallets WHERE org_id = $1`, orgID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, orgID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenants WHERE code IN ($1, $2)`, tenantA, tenantB)
	})

	// 以 tenantB 调用：同名用户不属于 tenantB ⇒ 不得解析到 tenantA 的用户。
	blockedB, err := svc.PreCheckOrgAndUserForOwnerAfterTenant(ctx, tenantB, username, fmt.Sprintf("req-b-%d", suffix), 100)
	require.NoError(t, err)
	assert.Nil(t, blockedB, "owner lookup must be scoped to tenantID; tenantA's user must not block tenantB")

	// 以 tenantA 调用：org 钱包 block ⇒ 必须阻断（证明上面的 nil 不是门本身失效）。
	blockedA, err := svc.PreCheckOrgAndUserForOwnerAfterTenant(ctx, tenantA, username, fmt.Sprintf("req-a-%d", suffix), 100)
	require.NoError(t, err)
	require.NotNil(t, blockedA, "tenantA owner over-limit must block")
	assert.False(t, blockedA.Allow)
}

// Prove that the asynchronous audit writes reached the isolated connection
// before its temporary tables and pool are released.
func waitForQuotaLogs(t *testing.T, s *Service, want int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var n int
		return s.pool.QueryRow(context.Background(), "SELECT count(*) FROM billing_precheck_log").Scan(&n) == nil && n == want
	}, 3*time.Second, 10*time.Millisecond)
}

func TestTieredBillingOwnerIndependentTenantGate(t *testing.T) {
	ctx := context.Background()
	for _, owner := range []string{"", "ghost", "ada"} {
		t.Run("owner="+owner, func(t *testing.T) {
			s := quotaTestService(t)
			exec := func(stmt string) { t.Helper(); _, err := s.pool.Exec(ctx, stmt); require.NoError(t, err) }
			check := func(cost int64, blocked bool) {
				t.Helper()
				d, err := s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", owner, "request", cost)
				require.NoError(t, err)
				if blocked {
					require.NotNil(t, d)
					require.False(t, d.Allow)
				} else if d != nil {
					require.True(t, d.Allow)
				}
			}
			exec("INSERT INTO period_quota_policies(scope,subject_key,period,limit_credits,overage_policy,enabled) VALUES('tenant','sample','monthly',1,'block',true)")
			check(2, true)
			exec("DELETE FROM period_quota_policies")
			check(2, false)
			exec("UPDATE tenant_credit_wallets SET balance_credits=0")
			check(0, true)
			exec("INSERT INTO tenant_subscriptions(tenant_id,status,period_start,quota_remaining,period_end) VALUES ('sample','active',now(),8,now()+interval '1 day')")
			check(8, false)
			check(9, true)
			exec("UPDATE tenant_credit_wallets SET balance_credits=5")
			check(13, false)
			check(14, true)
			// Seven tenant decisions. The three admitted requests also
			// reach both lower levels when the owner resolves.
			expected := 7
			if owner == "ada" {
				expected += 3 * 2
			}
			waitForQuotaLogs(t, s, expected)
		})
	}
}
func TestTieredWalletLimitsAndRestoration(t *testing.T) {
	ctx := context.Background()
	for _, scope := range []string{"org", "user"} {
		t.Run(scope, func(t *testing.T) {
			s := quotaTestService(t)
			update := func(stmt string) {
				t.Helper()
				_, err := s.pool.Exec(ctx, "UPDATE "+scope+"_credit_wallets SET "+stmt)
				require.NoError(t, err)
			}
			check := func(cost int64, blocked bool) {
				t.Helper()
				d, err := s.PreCheckOrgAndUserForOwnerWithRequest(ctx, "sample", "ada", "audio", cost)
				require.NoError(t, err)
				if blocked {
					require.NotNil(t, d)
					require.False(t, d.Allow)
				} else if d != nil {
					require.True(t, d.Allow)
				}
			}
			update("balance_credits=0")
			check(0, true)
			update("balance_credits=5")
			check(5, false)
			check(6, true)
			update("credit_limit_credits=5,credit_policy='warn'")
			check(10, false)
			check(11, true)
			update("balance_credits=-5")
			check(0, true)
			update("balance_credits=40")
			check(10, false)
			// Each request reaches the tenant and organization, but an
			// organization rejection skips the user query and audit.
			expected := 7 * 3
			if scope == "org" {
				expected -= 4
			}
			waitForQuotaLogs(t, s, expected)
		})
	}
}

package casdoor

// directory_sync_test.go —— 2026-12-17（Casdoor 统一决策轮）目录同步判据。
//
// 钉住语义（每条对应设计承诺）：
//   ① 组织 → tenants 幂等 upsert（不覆盖本地 status）；
//   ② 未物化的 Casdoor 用户 ⇒ 建本地 users 行 + 写 auth_id_mapping 链接；
//   ③ 角色口径与登录路径同源（admin ⇒ super_admin，tenant_admin ⇒ tenant_admin）；
//   ④ isForbidden ⇒ enabled=false；
//   ⑤ 拉取失败 / 用户列表不可证完整 ⇒ 整轮不完整、**跳过缺席停用**（不丢数据）；
//   ⑥ 用户名撞全局唯一键 ⇒ 记 Conflicts、不静默改名；
//   ⑦ HTTP 读面：凭据走 Basic 头（不进 URL）、分页按 data2 总数核对、短页判完；
//   ⑧ 变异守卫：改判据输入（角色 / metadata.users_id）输出必须跟着变。

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	casdoorsdk "github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── 假目录源 ────────────────────────────────────────────────────────────

type fakeDirectorySource struct {
	orgs       []DirectoryOrganization
	orgsErr    error
	users      map[string][]DirectoryUser
	complete   map[string]bool
	usersErr   map[string]error
	usersCalls int
}

func (f *fakeDirectorySource) Organizations(ctx context.Context) ([]DirectoryOrganization, error) {
	if f.orgsErr != nil {
		return nil, f.orgsErr
	}
	return f.orgs, nil
}

func (f *fakeDirectorySource) Users(ctx context.Context, org string) ([]DirectoryUser, bool, error) {
	f.usersCalls++
	if err, bad := f.usersErr[org]; bad && err != nil {
		return nil, false, err
	}
	done, ok := f.complete[org]
	if !ok {
		done = true
	}
	return f.users[org], done, nil
}

// ── ① 角色映射（与登录路径同一判据）───────────────────────────────────────

func TestMapCasdoorRoleNames_ClosedSet(t *testing.T) {
	cases := []struct {
		names []string
		want  string
	}{
		{[]string{"admin"}, "super_admin"},
		{[]string{"super_admin"}, "super_admin"},
		{[]string{"super-admin"}, "super_admin"},
		{[]string{"tenant_admin"}, "tenant_admin"},
		{[]string{"tenant-admin"}, "tenant_admin"},
		{[]string{"org_admin"}, "org_admin"},
		{[]string{"org-admin"}, "org_admin"},
		// ★ 2026-12-30（W2 轮）：T-04 新增的两个可授权角色必须在映射表里
		//   （此前只认前三个 ⇒ 授予后被目录同步/登录都读成 user，且写路径
		//   还会把该用户从全部受管角色里摘掉）。
		{[]string{"content_auditor"}, "content_auditor"},
		{[]string{"content-auditor"}, "content_auditor"},
		{[]string{"ops_readonly"}, "ops_readonly"},
		{[]string{"ops-readonly"}, "ops_readonly"},
		{[]string{"some-other"}, "user"},
		{[]string{}, "user"},
		{nil, "user"},
		// ★ 多角色 ⇒ **按固定优先级**取最高角色（不再依赖 Casdoor 角色数组的
		//   返回顺序：同挂 admin + org_admin 时低角色在前会被误取成 org_admin）。
		{[]string{"tenant_admin", "admin"}, "super_admin"},
		{[]string{"admin", "tenant_admin"}, "super_admin"},
		{[]string{"org_admin", "tenant_admin"}, "tenant_admin"},
		{[]string{"ops_readonly", "content_auditor"}, "content_auditor"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, mapCasdoorRoleNames(tc.names), "names=%v", tc.names)
	}
}

// mapCasdoorRoleList 返回**完整角色集**（主角色在首、按固定优先级、去重）。
// ★ 登录（mapRoles）／目录同步（upsertUser）／登录物化（casdoorUserRole）／
//
//	用户管理（convertUser）必须走同一判据 ⇒ 否则「列表里是 tenant_admin、
//	登录后是 super_admin」这种漂移会再次出现。
func TestMapCasdoorRoleList_PriorityAndDedup(t *testing.T) {
	assert.Equal(t, []string{"super_admin"}, mapCasdoorRoleList([]string{"admin"}))
	assert.Equal(t, []string{"super_admin"}, mapCasdoorRoleList([]string{"super-admin"}))
	assert.Equal(t, []string{"tenant_admin", "org_admin"},
		mapCasdoorRoleList([]string{"tenant_admin", "org_admin"}))
	// ★ 顺序无关 ⇒ 高权限恒在前
	assert.Equal(t, []string{"super_admin", "tenant_admin"},
		mapCasdoorRoleList([]string{"tenant_admin", "admin"}))
	assert.Equal(t, []string{"super_admin", "tenant_admin"},
		mapCasdoorRoleList([]string{"admin", "tenant_admin"}))
	// ★ 去重（admin 与 super_admin 是同一个本地角色的两个写法）
	assert.Equal(t, []string{"super_admin"},
		mapCasdoorRoleList([]string{"admin", "super_admin", "admin"}))
	// ★ 未知角色 ⇒ 回落 user（且不得把未知角色带进数组）
	assert.Equal(t, []string{"user"}, mapCasdoorRoleList(nil))
	assert.Equal(t, []string{"user"}, mapCasdoorRoleList([]string{"nope"}))
	assert.Equal(t, []string{"tenant_admin"},
		mapCasdoorRoleList([]string{"tenant_admin", "nope"}))
}

// 登录路径 mapRole 仍走同一判据（不得静默偏离）。
func TestAuthProviderMapRole_UsesSharedMapping(t *testing.T) {
	p := &CasdoorAuthProvider{}
	u := &casdoorsdk.User{Roles: []*casdoorsdk.Role{{Name: "admin"}}}
	assert.Equal(t, "super_admin", p.mapRole(u))
	u2 := &casdoorsdk.User{Roles: []*casdoorsdk.Role{nil, {Name: "org_admin"}}}
	assert.Equal(t, "org_admin", p.mapRole(u2))
	assert.Equal(t, "user", p.mapRole(nil))
}

// ── ② 未物化用户 ⇒ 建行 + 建映射 + 建链接 ─────────────────────────────────

func TestDirectorySync_CreatesMirrorUser(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs: []DirectoryOrganization{{Name: "built-in", DisplayName: "默认组织", Tags: []string{"default org"}}},
		users: map[string][]DirectoryUser{
			"built-in": {{ID: "uuid-1", Owner: "built-in", Name: "alice", DisplayName: "Alice", Email: "a@example.com", RoleNames: []string{"admin"}}},
		},
	}
	syncer := NewDirectorySyncer(mock, src)

	// 组织镜像
	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "默认组织", "default org", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))

	// MapOrCreate：先查无映射 ⇒ 建映射
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-1", "built-in").
		WillReturnError(pgx.ErrNoRows)
	mock.ExpectQuery(`INSERT INTO auth_id_mapping`).
		WithArgs("uuid-1", "casdoor", "built-in", "alice", "Alice", "a@example.com").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9001))

	// metadata 无 users_id ⇒ 未物化
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9001).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow(""))

	// 建行前保证租户有默认组织（1004B 触发器要求；已有默认组织 ⇒ 只补钱包）
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("built-in").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(77))
	mock.ExpectExec(`INSERT INTO org_credit_wallets`).
		WithArgs(77, "built-in").
		WillReturnResult(pgxmock.NewResult("INSERT", 0))

	// INSERT users：role=super_admin（RBAC admin），roles=[super_admin]
	mock.ExpectQuery(`INSERT INTO users`).
		WithArgs("built-in", "alice", pgxmock.AnyArg(), "Alice", "a@example.com", "super_admin", []string{"super_admin"}, true, pgxmock.AnyArg(), nil).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(501))

	// 回写 metadata.users_id
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9001, 501).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	// 缺席停用（本轮完整且见到 1 人；没有其它行受影响）
	mock.ExpectExec(`UPDATE users u`).
		WithArgs([]int32{501}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Organizations)
	assert.Equal(t, 1, rep.UsersSeen)
	assert.Equal(t, 1, rep.UsersCreated)
	assert.Zero(t, rep.UsersUpdated)
	assert.Zero(t, rep.Failures)
	assert.Zero(t, rep.Conflicts)
	assert.True(t, rep.Complete)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ── ②b 租户无默认组织 ⇒ 建默认组织 + 钱包（211 现网 155 例落不下用户的根修）──

func TestDirectorySync_CreatesDefaultOrganizationWhenMissing(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs:  []DirectoryOrganization{{Name: "redclaw"}},
		users: map[string][]DirectoryUser{"redclaw": {{ID: "uuid-r1", Owner: "redclaw", Name: "alice"}}},
	}
	syncer := NewDirectorySyncer(mock, src)

	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("redclaw", "redclaw", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-r1", "redclaw").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9007))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9007, "casdoor", "uuid-r1", "", "", "alice").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9007).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow(""))

	// 无默认组织 ⇒ INSERT organizations（is_default=true）+ 钱包
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("redclaw").
		WillReturnError(pgx.ErrNoRows)
	mock.ExpectQuery(`INSERT INTO organizations`).
		WithArgs("redclaw", "redclaw_default_org", pgxmock.AnyArg()).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(88))
	mock.ExpectExec(`INSERT INTO org_credit_wallets`).
		WithArgs(88, "redclaw").
		WillReturnResult(pgxmock.NewResult("INSERT", 1))

	// 触发器 ensure_user_has_org 现在能取到默认组织 ⇒ INSERT users 成功
	mock.ExpectQuery(`INSERT INTO users`).
		WithArgs("redclaw", "alice", pgxmock.AnyArg(), "", "", "user", []string{"user"}, true, pgxmock.AnyArg(), nil).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(601))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9007, 601).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectExec(`UPDATE users u`).
		WithArgs([]int32{601}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.UsersCreated)
	assert.Zero(t, rep.Failures)
	assert.Zero(t, rep.Conflicts)
	assert.True(t, rep.Complete)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ── ②c 生产事务路径：默认组织 + INSERT users + 切链同一事务提交 ────────────

func TestDirectorySync_CreatesMirrorUserInTransaction(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs: []DirectoryOrganization{{Name: "built-in", DisplayName: "默认组织"}},
		users: map[string][]DirectoryUser{
			"built-in": {{ID: "uuid-1", Owner: "built-in", Name: "alice", DisplayName: "Alice", Email: "a@example.com", RoleNames: []string{"admin"}}},
		},
	}
	syncer := NewDirectorySyncer(mock, src)

	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "默认组织", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-1", "built-in").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9001))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9001, "casdoor", "uuid-1", "Alice", "a@example.com", "alice").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9001).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow(""))

	// 事务内：默认组织 → INSERT users → 切链，随后提交（原子）
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("built-in").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(77))
	mock.ExpectExec(`INSERT INTO org_credit_wallets`).
		WithArgs(77, "built-in").
		WillReturnResult(pgxmock.NewResult("INSERT", 0))
	mock.ExpectQuery(`INSERT INTO users`).
		WithArgs("built-in", "alice", pgxmock.AnyArg(), "Alice", "a@example.com", "super_admin", []string{"super_admin"}, true, pgxmock.AnyArg(), nil).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(501))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9001, 501).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectCommit()

	mock.ExpectExec(`UPDATE users u`).
		WithArgs([]int32{501}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.UsersCreated)
	assert.Zero(t, rep.Failures)
	assert.True(t, rep.Complete)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ── ③ 已物化用户 ⇒ UPDATE（只写 Casdoor 拥有列）＋ 角色随 RBAC ────────────

func TestDirectorySync_UpdatesMaterializedUser(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs: []DirectoryOrganization{{Name: "built-in", DisplayName: "默认组织"}},
		users: map[string][]DirectoryUser{
			"built-in": {{ID: "uuid-2", Owner: "built-in", Name: "bob", DisplayName: "Bob", Email: "b@example.com", RoleNames: []string{"org_admin"}}},
		},
	}
	syncer := NewDirectorySyncer(mock, src)

	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "默认组织", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))

	// 映射已存在
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-2", "built-in").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9002))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9002, "casdoor", "uuid-2", "Bob", "b@example.com", "bob").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	// metadata.users_id 已有 ⇒ 411
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9002).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow("411"))

	// UPDATE users（角色 org_admin ⇒ org_admin；enabled=true）
	mock.ExpectExec(`UPDATE users`).
		WithArgs(411, "Bob", "b@example.com", true, "org_admin", []string{"org_admin"}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	mock.ExpectExec(`UPDATE users u`).
		WithArgs([]int32{411}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.UsersSeen)
	assert.Zero(t, rep.UsersCreated)
	assert.Equal(t, 1, rep.UsersUpdated)
	assert.True(t, rep.Complete)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ── ④ isForbidden ⇒ enabled=false（既有行被停用）─────────────────────────

func TestDirectorySync_ForbiddenUserDisabled(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs: []DirectoryOrganization{{Name: "built-in"}},
		users: map[string][]DirectoryUser{
			"built-in": {{ID: "uuid-3", Owner: "built-in", Name: "carol", IsForbidden: true}},
		},
	}
	syncer := NewDirectorySyncer(mock, src)

	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "built-in", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))

	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-3", "built-in").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9003))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9003, "casdoor", "uuid-3", "", "", "carol").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9003).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow("412"))

	// enabled=false（IsForbidden）
	mock.ExpectExec(`UPDATE users`).
		WithArgs(412, "", "", false, "user", []string{"user"}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	mock.ExpectExec(`UPDATE users u`).
		WithArgs([]int32{412}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.UsersUpdated)
	assert.True(t, rep.Complete)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑤ 拉取失败 ⇒ 整轮不完整 + 跳过缺席停用（不丢数据）────────────────────

func TestDirectorySync_FetchFailureSkipsAbsencePass(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs:     []DirectoryOrganization{{Name: "built-in"}},
		usersErr: map[string]error{"built-in": assert.AnError},
	}
	syncer := NewDirectorySyncer(mock, src)

	// 组织仍 upsert（无害、幂等）
	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "built-in", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	// 不期望任何 UPDATE users u（缺席停用）—— 若调用则 ExpectationsWereMet 会红

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.False(t, rep.Complete, "fetch failure must mark the round incomplete")
	assert.Equal(t, 1, rep.Failures)
	assert.Zero(t, rep.UsersDisabled)
	assert.NoError(t, mock.ExpectationsWereMet(), "absence pass must be suppressed on incomplete round")
}

// 用户列表未证完整（complete=false）⇒ 同样不得做缺席停用。
func TestDirectorySync_IncompleteUserListSkipsAbsencePass(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs:     []DirectoryOrganization{{Name: "built-in"}},
		users:    map[string][]DirectoryUser{"built-in": {{ID: "uuid-4", Owner: "built-in", Name: "dave"}}},
		complete: map[string]bool{"built-in": false},
	}
	syncer := NewDirectorySyncer(mock, src)

	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "built-in", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-4", "built-in").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9004))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9004, "casdoor", "uuid-4", "", "", "dave").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9004).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow("413"))
	mock.ExpectExec(`UPDATE users`).
		WithArgs(413, "", "", true, "user", []string{"user"}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.False(t, rep.Complete)
	assert.Zero(t, rep.UsersDisabled)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 组织列表本身拿不到 ⇒ 整轮作废（err 非 nil）、零 DB 写入。
func TestDirectorySync_OrgFetchErrorAborts(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	syncer := NewDirectorySyncer(mock, &fakeDirectorySource{orgsErr: assert.AnError})
	rep, err := syncer.SyncOnce(context.Background())
	require.Error(t, err)
	assert.False(t, rep.Complete)
	assert.Equal(t, 0, srcUsersCalls(syncer))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func srcUsersCalls(s *DirectorySyncer) int {
	if f, ok := s.source.(*fakeDirectorySource); ok {
		return f.usersCalls
	}
	return 0
}

// ── ⑥ 用户名撞全局唯一键 ⇒ 记 Conflicts，不静默改名 ───────────────────────

func TestDirectorySync_UsernameConflictRecorded(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs:  []DirectoryOrganization{{Name: "built-in"}},
		users: map[string][]DirectoryUser{"built-in": {{ID: "uuid-5", Owner: "built-in", Name: "taken"}}},
	}
	syncer := NewDirectorySyncer(mock, src)

	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "built-in", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-5", "built-in").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9005))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9005, "casdoor", "uuid-5", "", "", "taken").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9005).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow(""))
	// 建行前保证租户有默认组织（1004B 触发器要求）
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("built-in").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(77))
	mock.ExpectExec(`INSERT INTO org_credit_wallets`).
		WithArgs(77, "built-in").
		WillReturnResult(pgxmock.NewResult("INSERT", 0))
	mock.ExpectQuery(`INSERT INTO users`).
		WithArgs("built-in", "taken", pgxmock.AnyArg(), "", "", "user", []string{"user"}, true, pgxmock.AnyArg(), nil).
		WillReturnError(&pgConflict{msg: "duplicate key value violates unique constraint \"users_username_key\""})

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Conflicts)
	assert.Zero(t, rep.UsersCreated)
	assert.Zero(t, rep.Failures, "conflict is a data condition, not a failure")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ── ⑦ HTTP 读面：Basic 头 / 不带凭据进 URL / 分页核对 ──────────────────────

func TestDirectoryHTTPSource_OrganizationsAndBasicAuth(t *testing.T) {
	var gotAuth, gotRawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotRawQuery = r.URL.RawQuery
		if r.URL.Path != "/api/get-organizations" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","data":[{"owner":"admin","name":"built-in","displayName":"默认","tags":["t1"],"createdTime":"2026-12-01T10:00:00+08:00"}]}`))
	}))
	defer srv.Close()

	src := NewDirectoryHTTPSource(srv.URL, "llm-gateway-bff", "s3cr3t-value")
	orgs, err := src.Organizations(context.Background())
	require.NoError(t, err)
	require.Len(t, orgs, 1)
	assert.Equal(t, "built-in", orgs[0].Name)
	assert.Equal(t, "默认", orgs[0].DisplayName)
	assert.Equal(t, []string{"t1"}, orgs[0].Tags)

	// 凭据走 Basic 头
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("llm-gateway-bff:s3cr3t-value"))
	assert.Equal(t, want, gotAuth)
	// secret 绝不进 URL
	assert.NotContains(t, gotRawQuery, "s3cr3t-value")
}

func TestDirectoryHTTPSource_UsersPaginatedWithTotal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// ★ 2026-12-30（W2 轮）：角色成员关系只存在 role.users ⇒ 目录同步必须
		//   逐组织拉 /api/get-roles 反查（/api/get-users 只读 user 表、roles 是
		//   虚拟字段、列表响应的 roles 恒空）⇒ 假服务端也必须提供 get-roles。
		if r.URL.Path == "/api/get-roles" {
			if r.URL.Query().Get("owner") != "built-in" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","data":[
				{"owner":"built-in","name":"tenant_admin","users":["built-in/b"]}
			]}`))
			return
		}
		if r.URL.Path != "/api/get-users" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("owner") != "built-in" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("p") {
		case "1":
			_, _ = w.Write([]byte(`{"status":"ok","data":[
				{"id":"u1","owner":"built-in","name":"a","displayName":"A","roles":[{"name":"admin"}]},
				{"id":"u2","owner":"built-in","name":"b"}
			],"data2":3}`))
		case "2":
			_, _ = w.Write([]byte(`{"status":"ok","data":[
				{"id":"u3","owner":"built-in","name":"c","isForbidden":true}
			],"data2":3}`))
		default:
			_, _ = w.Write([]byte(`{"status":"ok","data":[],"data2":3}`))
		}
	}))
	defer srv.Close()

	src := NewDirectoryHTTPSource(srv.URL, "c", "s")
	src.SetPageSize(2)
	users, complete, err := src.Users(context.Background(), "built-in")
	require.NoError(t, err)
	assert.True(t, complete)
	require.Len(t, users, 3)
	assert.Equal(t, []string{"admin"}, users[0].RoleNames)
	// ★ 用户 b 的角色只存在于 role.users（get-users 不带 roles）⇒ 必须被反查补上
	assert.Equal(t, []string{"tenant_admin"}, users[1].RoleNames)
	assert.True(t, users[2].IsForbidden)
}

// ★ 2026-12-30（W2 轮）：get-roles 拉取失败 ⇒ **该组织本轮作废**（fail-closed）。
//
//	绝不能把「拉不到角色」当成「没有角色」⇒ 那会把全部镜像用户的 role/roles
//	覆盖成 user（这正是本轮要修的线上缺陷）。
func TestDirectoryHTTPSource_RoleFetchFailureIsFailClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/get-roles" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","data":[{"id":"u1","owner":"built-in","name":"a"}]}`))
	}))
	defer srv.Close()

	src := NewDirectoryHTTPSource(srv.URL, "c", "s")
	users, complete, err := src.Users(context.Background(), "built-in")
	require.Error(t, err, "拉不到角色 ⇒ 必须报错（fail-closed），不得当「没有角色」")
	assert.Empty(t, users)
	assert.False(t, complete)
}

// data2 缺失 ⇒ 以「末页短页」判定完整。
func TestDirectoryHTTPSource_ShortPageCompletesWithoutTotal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("p") {
		case "1":
			_, _ = w.Write([]byte(`{"status":"ok","data":[{"id":"u1","owner":"built-in","name":"a"},{"id":"u2","owner":"built-in","name":"b"}]}`))
		default:
			_, _ = w.Write([]byte(`{"status":"ok","data":[{"id":"u3","owner":"built-in","name":"c"}]}`))
		}
	}))
	defer srv.Close()

	src := NewDirectoryHTTPSource(srv.URL, "c", "s")
	src.SetPageSize(2)
	users, complete, err := src.Users(context.Background(), "built-in")
	require.NoError(t, err)
	assert.True(t, complete)
	require.Len(t, users, 3)
}

// 服务端不按页切分（每页都返回同一批、无 data2）⇒ 无法证明取全 ⇒ complete=false。
func TestDirectoryHTTPSource_RepeatedPageIsNotComplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","data":[{"id":"u1","owner":"built-in","name":"a"},{"id":"u2","owner":"built-in","name":"b"}]}`))
	}))
	defer srv.Close()

	src := NewDirectoryHTTPSource(srv.URL, "c", "s")
	src.SetPageSize(2)
	users, complete, err := src.Users(context.Background(), "built-in")
	require.NoError(t, err)
	assert.False(t, complete, "a repeated page is no proof of completeness")
	require.Len(t, users, 2, "dedupe keeps only distinct users")
}

// 空组织（第一页就是空）⇒ 合法完整（0 人），不是「不证完整」。
func TestDirectoryHTTPSource_EmptyOrgIsComplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","data":[]}`))
	}))
	defer srv.Close()

	src := NewDirectoryHTTPSource(srv.URL, "c", "s")
	src.SetPageSize(2)
	users, complete, err := src.Users(context.Background(), "built-in")
	require.NoError(t, err)
	assert.True(t, complete)
	assert.Empty(t, users)
}

// 非 ok 信封 ⇒ 报错（不把错误当空集）。
func TestDirectoryHTTPSource_EnvelopeErrorIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"error","msg":"permission denied"}`))
	}))
	defer srv.Close()

	src := NewDirectoryHTTPSource(srv.URL, "c", "s")
	_, err := src.Organizations(context.Background())
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "permission denied"), "got: %v", err)
}

// ── ⑧ 解析助手 ──────────────────────────────────────────────────────────

func TestParseCasdoorTime(t *testing.T) {
	assert.True(t, parseCasdoorTime("").IsZero()) // 空串 ⇒ 零值
	assert.True(t, parseCasdoorTime("2026-12-16T10:00:00+08:00").Year() == 2026)
	assert.True(t, parseCasdoorTime("2026-12-16T10:00:00").Year() == 2026)
	assert.True(t, parseCasdoorTime("not-a-time").IsZero())
}

func TestParseData2Int(t *testing.T) {
	n, ok := parseData2Int([]byte(`3`))
	assert.True(t, ok)
	assert.Equal(t, 3, n)
	n, ok = parseData2Int([]byte(`"7"`))
	assert.True(t, ok)
	assert.Equal(t, 7, n)
	_, ok = parseData2Int([]byte(`null`))
	assert.False(t, ok)
	_, ok = parseData2Int(nil)
	assert.False(t, ok)
}

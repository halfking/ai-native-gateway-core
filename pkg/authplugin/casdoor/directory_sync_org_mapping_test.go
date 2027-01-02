package casdoor

// directory_sync_org_mapping_test.go —— 2026-12-02 组织映射（1011）与目录同步的接线判据。
//
// 钉住语义：
//   ① HTTP 目录源解析 Casdoor 用户的 affiliation/tag/type 候选键；
//   ② 目录同步「新建」镜像行时按 CASDOOR_ORG_MAPPING_* 规则写 org_id（与登录物化同口径：
//      规则表查询带 tenant_id + source_type + enabled=TRUE，组织查询带 tenant_id + enabled=TRUE）；
//   ③ 未装配 / 未命中规则 ⇒ org_id 传 NULL（由 1004B 触发器分配租户默认组织，行为不变）；
//   ④ FailOpen=false 且本地组织缺失 ⇒ 不建行、计 Failure（不静默落默认组织）；
//   ⑤ 已物化用户 UPDATE 路径不解析组织映射、不覆盖 org_id。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDirectoryHTTPSource_ParsesOrgMappingFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/get-roles" {
			_, _ = w.Write([]byte(`{"status":"ok","data":[]}`))
			return
		}
		if r.URL.Path != "/api/get-users" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","data":[
			{"id":"u1","owner":"built-in","name":"a","affiliation":"dept-rd","tag":"team-x","type":"staff"}
		],"data2":1}`))
	}))
	defer srv.Close()

	src := NewDirectoryHTTPSource(srv.URL, "c", "s")
	users, complete, err := src.Users(context.Background(), "built-in")
	require.NoError(t, err)
	require.True(t, complete)
	require.Len(t, users, 1)
	assert.Equal(t, "dept-rd", users[0].Affiliation)
	assert.Equal(t, "team-x", users[0].Tag)
	assert.Equal(t, "staff", users[0].UserType)
}

// ① 新建行：命中映射 ⇒ INSERT users 的 org_id 参数为映射到的组织 ID。
func TestDirectorySync_OrgMappingOnInsert(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs: []DirectoryOrganization{{Name: "built-in"}},
		users: map[string][]DirectoryUser{
			"built-in": {{ID: "uuid-m1", Owner: "built-in", Name: "alice", Affiliation: "dept-rd"}},
		},
	}
	syncer := NewDirectorySyncer(mock, src)
	syncer.SetOrgMapper(NewOrgMapper(mock, &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceAffiliation,
		FailOpen: true,
	}))

	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "built-in", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-m1", "built-in").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9101))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9101, "casdoor", "uuid-m1", "", "", "alice").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9101).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow(""))

	// 组织映射规则：同租户 + source_type + enabled
	mock.ExpectQuery(`SELECT local_org_code[\s\S]*FROM casdoor_org_mapping[\s\S]*tenant_id = \$1[\s\S]*mapping_key = \$2[\s\S]*source_type = \$3[\s\S]*enabled = TRUE`).
		WithArgs("built-in", "dept-rd", "affiliation").
		WillReturnRows(pgxmock.NewRows([]string{"local_org_code"}).AddRow("rd-team"))
	// 本地组织：同租户 + enabled（跨租户/停用组织不会被映射）
	mock.ExpectQuery(`SELECT id[\s\S]*FROM organizations[\s\S]*tenant_id = \$1[\s\S]*code = \$2[\s\S]*enabled = TRUE`).
		WithArgs("built-in", "rd-team").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(42))

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("built-in").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(77))
	mock.ExpectExec(`INSERT INTO org_credit_wallets`).
		WithArgs(77, "built-in").
		WillReturnResult(pgxmock.NewResult("INSERT", 0))
	mock.ExpectQuery(`INSERT INTO users`).
		WithArgs("built-in", "alice", pgxmock.AnyArg(), "", "", "user", []string{"user"}, true, pgxmock.AnyArg(), 42).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(701))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9101, 701).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectCommit()
	mock.ExpectExec(`UPDATE users u`).
		WithArgs([]int32{701}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.UsersCreated)
	assert.Zero(t, rep.Failures)
	assert.True(t, rep.Complete)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ② 规则不存在 ⇒ fail-open：不查本地组织，INSERT usize org_id = NULL（触发器落默认组织）。
func TestDirectorySync_OrgMappingRuleMissingFallsBackToNull(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs: []DirectoryOrganization{{Name: "built-in"}},
		users: map[string][]DirectoryUser{
			"built-in": {{ID: "uuid-m2", Owner: "built-in", Name: "bob", Affiliation: "unknown-dept"}},
		},
	}
	syncer := NewDirectorySyncer(mock, src)
	syncer.SetOrgMapper(NewOrgMapper(mock, &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceAffiliation,
		FailOpen: true,
	}))

	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "built-in", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-m2", "built-in").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9102))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9102, "casdoor", "uuid-m2", "", "", "bob").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9102).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow(""))
	mock.ExpectQuery(`SELECT local_org_code`).
		WithArgs("built-in", "unknown-dept", "affiliation").
		WillReturnError(pgx.ErrNoRows)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("built-in").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(77))
	mock.ExpectExec(`INSERT INTO org_credit_wallets`).
		WithArgs(77, "built-in").
		WillReturnResult(pgxmock.NewResult("INSERT", 0))
	mock.ExpectQuery(`INSERT INTO users`).
		WithArgs("built-in", "bob", pgxmock.AnyArg(), "", "", "user", []string{"user"}, true, pgxmock.AnyArg(), nil).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(702))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9102, 702).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectCommit()
	mock.ExpectExec(`UPDATE users u`).
		WithArgs([]int32{702}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.UsersCreated)
	assert.Zero(t, rep.Failures)
	assert.True(t, rep.Complete)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ③ FailOpen=false 且本地组织缺失 ⇒ 不建行、计 Failure（不静默落到默认组织）。
func TestDirectorySync_OrgMappingFailClosedSkipsInsert(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs: []DirectoryOrganization{{Name: "built-in"}},
		users: map[string][]DirectoryUser{
			"built-in": {{ID: "uuid-m3", Owner: "built-in", Name: "carol", Affiliation: "dept-ghost"}},
		},
	}
	syncer := NewDirectorySyncer(mock, src)
	syncer.SetOrgMapper(NewOrgMapper(mock, &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceAffiliation,
		FailOpen: false,
	}))

	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "built-in", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-m3", "built-in").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9103))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9103, "casdoor", "uuid-m3", "", "", "carol").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9103).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow(""))
	mock.ExpectQuery(`SELECT local_org_code`).
		WithArgs("built-in", "dept-ghost", "affiliation").
		WillReturnRows(pgxmock.NewRows([]string{"local_org_code"}).AddRow("ghost"))
	mock.ExpectQuery(`SELECT id[\s\S]*FROM organizations[\s\S]*tenant_id = \$1[\s\S]*code = \$2[\s\S]*enabled = TRUE`).
		WithArgs("built-in", "ghost").
		WillReturnError(pgx.ErrNoRows)

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.Zero(t, rep.UsersCreated)
	assert.Equal(t, 1, rep.Failures)
	assert.False(t, rep.Complete)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ④ 已物化用户：UPDATE 路径不解析组织映射、不覆盖 org_id（映射器装配了也不查规则表）。
func TestDirectorySync_OrgMappingNotAppliedToMaterializedUser(t *testing.T) {
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	src := &fakeDirectorySource{
		orgs: []DirectoryOrganization{{Name: "built-in"}},
		users: map[string][]DirectoryUser{
			"built-in": {{ID: "uuid-m4", Owner: "built-in", Name: "dave", DisplayName: "Dave", Affiliation: "dept-rd"}},
		},
	}
	syncer := NewDirectorySyncer(mock, src)
	syncer.SetOrgMapper(NewOrgMapper(mock, &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceAffiliation,
		FailOpen: true,
	}))

	mock.ExpectExec(`INSERT INTO tenants`).
		WithArgs("built-in", "built-in", "", pgxmock.AnyArg()).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mock.ExpectQuery(`SELECT internal_id FROM auth_id_mapping`).
		WithArgs("casdoor", "uuid-m4", "built-in").
		WillReturnRows(pgxmock.NewRows([]string{"internal_id"}).AddRow(9104))
	mock.ExpectExec(`UPDATE auth_id_mapping`).
		WithArgs(9104, "casdoor", "uuid-m4", "Dave", "", "dave").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectQuery(`SELECT COALESCE\(metadata->>'users_id', ''\) FROM auth_id_mapping`).
		WithArgs(9104).
		WillReturnRows(pgxmock.NewRows([]string{"users_id"}).AddRow("411"))
	// UPDATE users 的 SQL 不含 org_id（只写 Casdoor 拥有列）
	mock.ExpectExec(`UPDATE users[\s\S]*SET display_name = \$2, email = \$3, enabled = \$4, role = \$5, roles = \$6::text\[\], updated_at = now\(\)[\s\S]*WHERE id = \$1`).
		WithArgs(411, "Dave", "", true, "user", []string{"user"}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectExec(`UPDATE users u`).
		WithArgs([]int32{411}).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	rep, err := syncer.SyncOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, rep.UsersUpdated)
	assert.Zero(t, rep.Failures)
	assert.True(t, rep.Complete)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ⑤ 映射源选择：tag/type 各取对应字段；manual/disabled 不查库直接返回 0。
func TestOrgMapper_MapDirectoryUserToOrg_SourceSelection(t *testing.T) {
	u := DirectoryUser{Name: "alice", Affiliation: "aff-key", Tag: "tag-key", UserType: "type-key"}

	cases := []struct {
		name      string
		source    OrgMappingSource
		keyColumn string
		wantArg   string
	}{
		{"affiliation", OrgMappingSourceAffiliation, "affiliation", "aff-key"},
		{"tag", OrgMappingSourceTag, "tag", "tag-key"},
		{"type", OrgMappingSourceType, "type", "type-key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock, err := pgxmock.NewPool()
			require.NoError(t, err)
			defer mock.Close()

			m := NewOrgMapper(mock, &OrgMapperConfig{Enabled: true, Source: tc.source, FailOpen: true})
			mock.ExpectQuery(`SELECT local_org_code[\s\S]*source_type = \$3`).
				WithArgs("t1", tc.wantArg, tc.keyColumn).
				WillReturnRows(pgxmock.NewRows([]string{"local_org_code"}).AddRow("org-a"))
			mock.ExpectQuery(`SELECT id[\s\S]*FROM organizations[\s\S]*tenant_id = \$1[\s\S]*enabled = TRUE`).
				WithArgs("t1", "org-a").
				WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(31))

			orgID, err := m.MapDirectoryUserToOrg(context.Background(), u, "t1")
			require.NoError(t, err)
			assert.Equal(t, 31, orgID)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}

	// manual / disabled：不查库（mock 无任何期望）
	for _, cfg := range []*OrgMapperConfig{
		{Enabled: true, Source: OrgMappingSourceManual, FailOpen: true},
		{Enabled: true, Source: OrgMappingSourceDisabled, FailOpen: true},
		{Enabled: false, Source: OrgMappingSourceAffiliation, FailOpen: true},
	} {
		mock, err := pgxmock.NewPool()
		require.NoError(t, err)
		m := NewOrgMapper(mock, cfg)
		orgID, mErr := m.MapDirectoryUserToOrg(context.Background(), u, "t1")
		require.NoError(t, mErr)
		assert.Zero(t, orgID)
		assert.NoError(t, mock.ExpectationsWereMet())
		mock.Close()
	}

	// 映射键为空：不查规则表（mock 无任何期望）
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()
	m := NewOrgMapper(mock, &OrgMapperConfig{Enabled: true, Source: OrgMappingSourceAffiliation, FailOpen: true})
	orgID, mErr := m.MapDirectoryUserToOrg(context.Background(), DirectoryUser{Name: "nokey"}, "t1")
	require.NoError(t, mErr)
	assert.Zero(t, orgID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

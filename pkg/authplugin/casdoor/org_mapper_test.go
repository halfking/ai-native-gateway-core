package casdoor

import (
	"context"
	"errors"
	"testing"

	casdoorsdk "github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrgMapper_MapUserToOrg_Disabled(t *testing.T) {
	// 场景：组织映射未启用（Enabled=false）
	// 期望：返回 orgID=0, err=nil（使用本地原生组织管理）

	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	config := &OrgMapperConfig{
		Enabled:  false,
		Source:   OrgMappingSourceDisabled,
		FailOpen: true,
	}
	mapper := NewOrgMapper(mock, config)

	user := &casdoorsdk.User{
		Name:        "test-user",
		Affiliation: "research-dept",
	}

	orgID, err := mapper.MapUserToOrg(context.Background(), user, "default")

	assert.NoError(t, err)
	assert.Equal(t, 0, orgID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestOrgMapper_MapUserToOrg_ManualMode(t *testing.T) {
	// 场景：手动分配模式（Source=manual）
	// 期望：返回 orgID=0, err=nil（不自动映射，由管理界面手动分配）

	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	config := &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceManual,
		FailOpen: true,
	}
	mapper := NewOrgMapper(mock, config)

	user := &casdoorsdk.User{
		Name:        "test-user",
		Affiliation: "research-dept",
	}

	orgID, err := mapper.MapUserToOrg(context.Background(), user, "default")

	assert.NoError(t, err)
	assert.Equal(t, 0, orgID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestOrgMapper_MapUserToOrg_EmptyMappingKey(t *testing.T) {
	// 场景：映射键为空（User.Affiliation = ""）
	// 期望：返回 orgID=0, err=nil（fail-open）

	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	config := &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceAffiliation,
		FailOpen: true,
	}
	mapper := NewOrgMapper(mock, config)

	user := &casdoorsdk.User{
		Name:        "test-user",
		Affiliation: "", // 映射键为空
	}

	orgID, err := mapper.MapUserToOrg(context.Background(), user, "default")

	assert.NoError(t, err)
	assert.Equal(t, 0, orgID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestOrgMapper_MapUserToOrg_RuleNotFound_FailOpen(t *testing.T) {
	// 场景：映射规则不存在 + FailOpen=true
	// 期望：返回 orgID=0, err=nil（放行登录，不设置 org_id）

	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	config := &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceAffiliation,
		FailOpen: true,
	}
	mapper := NewOrgMapper(mock, config)

	user := &casdoorsdk.User{
		Name:        "test-user",
		Affiliation: "unknown-dept",
	}

	// Mock: 查询映射规则，返回无结果
	mock.ExpectQuery(`SELECT local_org_code FROM casdoor_org_mapping`).
		WithArgs("default", "unknown-dept", "affiliation").
		WillReturnError(errors.New("no rows in result set")) // 模拟查询失败或无结果

	orgID, err := mapper.MapUserToOrg(context.Background(), user, "default")

	assert.NoError(t, err)
	assert.Equal(t, 0, orgID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestOrgMapper_MapUserToOrg_LocalOrgNotFound_FailOpen(t *testing.T) {
	// 场景：映射规则存在，但本地组织不存在 + FailOpen=true
	// 期望：返回 orgID=0, err=nil（配置不一致，fail-open 放行）

	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	config := &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceAffiliation,
		FailOpen: true,
	}
	mapper := NewOrgMapper(mock, config)

	user := &casdoorsdk.User{
		Name:        "test-user",
		Affiliation: "research-dept",
	}

	// Mock: 查询映射规则，返回 org_code
	mock.ExpectQuery(`SELECT local_org_code FROM casdoor_org_mapping`).
		WithArgs("default", "research-dept", "affiliation").
		WillReturnRows(pgxmock.NewRows([]string{"local_org_code"}).AddRow("rd-team"))

	// Mock: 查询本地组织，返回无结果
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("default", "rd-team").
		WillReturnError(errors.New("no rows in result set")) // 模拟组织不存在

	orgID, err := mapper.MapUserToOrg(context.Background(), user, "default")

	assert.NoError(t, err)
	assert.Equal(t, 0, orgID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestOrgMapper_MapUserToOrg_LocalOrgNotFound_FailClosed(t *testing.T) {
	// 场景：映射规则存在，但本地组织不存在 + FailOpen=false
	// 期望：返回 orgID=0, err!=nil（拒绝登录）

	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	config := &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceAffiliation,
		FailOpen: false, // Fail-closed
	}
	mapper := NewOrgMapper(mock, config)

	user := &casdoorsdk.User{
		Name:        "test-user",
		Affiliation: "research-dept",
	}

	// Mock: 查询映射规则，返回 org_code
	mock.ExpectQuery(`SELECT local_org_code FROM casdoor_org_mapping`).
		WithArgs("default", "research-dept", "affiliation").
		WillReturnRows(pgxmock.NewRows([]string{"local_org_code"}).AddRow("rd-team"))

	// Mock: 查询本地组织，返回无结果
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("default", "rd-team").
		WillReturnError(errors.New("no rows"))

	orgID, err := mapper.MapUserToOrg(context.Background(), user, "default")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "local org")
	assert.Equal(t, 0, orgID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestOrgMapper_MapUserToOrg_Success_Affiliation(t *testing.T) {
	// 场景：映射成功（Source=affiliation）
	// 期望：返回 orgID > 0, err=nil

	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	config := &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceAffiliation,
		FailOpen: true,
	}
	mapper := NewOrgMapper(mock, config)

	user := &casdoorsdk.User{
		Name:        "test-user",
		Affiliation: "research-dept",
		Tag:         "ignored-tag",
		Type:        "ignored-type",
	}

	// Mock: 查询映射规则，返回 org_code
	mock.ExpectQuery(`SELECT local_org_code FROM casdoor_org_mapping`).
		WithArgs("default", "research-dept", "affiliation").
		WillReturnRows(pgxmock.NewRows([]string{"local_org_code"}).AddRow("rd-team"))

	// Mock: 查询本地组织，返回 org_id
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("default", "rd-team").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(42))

	orgID, err := mapper.MapUserToOrg(context.Background(), user, "default")

	assert.NoError(t, err)
	assert.Equal(t, 42, orgID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestOrgMapper_MapUserToOrg_Success_Tag(t *testing.T) {
	// 场景：映射成功（Source=tag）
	// 期望：返回 orgID > 0, err=nil

	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	config := &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceTag,
		FailOpen: true,
	}
	mapper := NewOrgMapper(mock, config)

	user := &casdoorsdk.User{
		Name:        "test-user",
		Affiliation: "ignored-affiliation",
		Tag:         "sales-team",
		Type:        "ignored-type",
	}

	// Mock: 查询映射规则，返回 org_code
	mock.ExpectQuery(`SELECT local_org_code FROM casdoor_org_mapping`).
		WithArgs("default", "sales-team", "tag").
		WillReturnRows(pgxmock.NewRows([]string{"local_org_code"}).AddRow("sales"))

	// Mock: 查询本地组织，返回 org_id
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("default", "sales").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(99))

	orgID, err := mapper.MapUserToOrg(context.Background(), user, "default")

	assert.NoError(t, err)
	assert.Equal(t, 99, orgID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestOrgMapper_MapUserToOrg_Success_Type(t *testing.T) {
	// 场景：映射成功（Source=type）
	// 期望：返回 orgID > 0, err=nil

	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	config := &OrgMapperConfig{
		Enabled:  true,
		Source:   OrgMappingSourceType,
		FailOpen: true,
	}
	mapper := NewOrgMapper(mock, config)

	user := &casdoorsdk.User{
		Name:        "test-user",
		Affiliation: "ignored-affiliation",
		Tag:         "ignored-tag",
		Type:        "admin-user",
	}

	// Mock: 查询映射规则，返回 org_code
	mock.ExpectQuery(`SELECT local_org_code FROM casdoor_org_mapping`).
		WithArgs("default", "admin-user", "type").
		WillReturnRows(pgxmock.NewRows([]string{"local_org_code"}).AddRow("admin-org"))

	// Mock: 查询本地组织，返回 org_id
	mock.ExpectQuery(`SELECT id FROM organizations`).
		WithArgs("default", "admin-org").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(1))

	orgID, err := mapper.MapUserToOrg(context.Background(), user, "default")

	assert.NoError(t, err)
	assert.Equal(t, 1, orgID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestOrgMapper_extractMappingKey(t *testing.T) {
	// 测试：extractMappingKey 根据 Source 提取正确的字段

	tests := []struct {
		name     string
		source   OrgMappingSource
		user     *casdoorsdk.User
		expected string
	}{
		{
			name:   "affiliation",
			source: OrgMappingSourceAffiliation,
			user: &casdoorsdk.User{
				Affiliation: "research-dept",
				Tag:         "other-tag",
				Type:        "other-type",
			},
			expected: "research-dept",
		},
		{
			name:   "tag",
			source: OrgMappingSourceTag,
			user: &casdoorsdk.User{
				Affiliation: "other-affiliation",
				Tag:         "sales-team",
				Type:        "other-type",
			},
			expected: "sales-team",
		},
		{
			name:   "type",
			source: OrgMappingSourceType,
			user: &casdoorsdk.User{
				Affiliation: "other-affiliation",
				Tag:         "other-tag",
				Type:        "admin-user",
			},
			expected: "admin-user",
		},
		{
			name:   "unknown source",
			source: OrgMappingSource("unknown"),
			user: &casdoorsdk.User{
				Affiliation: "affiliation",
				Tag:         "tag",
				Type:        "type",
			},
			expected: "",
		},
		{
			name:     "nil user",
			source:   OrgMappingSourceAffiliation,
			user:     nil,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mapper := &OrgMapper{
				config: &OrgMapperConfig{Source: tt.source},
			}
			result := mapper.extractMappingKey(tt.user)
			assert.Equal(t, tt.expected, result)
		})
	}
}

package maas

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ★ 2026-12-23（R-L463-2）：resolveUserOrgWithDefault 的返回契约。

// stubUserOrgRow 是 pgx.Row 的最小替身（不连数据库）。
type stubUserOrgRow struct {
	userID int
	orgID  int
}

func (r stubUserOrgRow) Scan(dest ...any) error {
	*(dest[0].(*int)) = r.userID
	*(dest[1].(*int)) = r.orgID
	return nil
}

type stubRowQuerier struct{ row pgx.Row }

func (q stubRowQuerier) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return q.row
}

// TestResolveUserOrgWithDefault_UserWithoutOrgReturnsUserID 钉 resolve 的契约：
// 「用户存在但解析不出组织（orgID=0）」时，必须仍把已解析出的 userID（>0）交还
// 调用方（同时返回错误）。R-L463-2 的调用方据此保留 userID、只跳过组织层。
//
// ★ 为什么用替身而不是真库用例：现行 schema 下该状态**物理不可达** ——
//
//	users.org_id 为 NOT NULL，且 trg_ensure_user_has_org 触发器要求租户有默认组织
//	（211 实测 users WHERE org_id IS NULL = 0 行）⇒ 真库无法插入这种种子用户
//	（实测报 P0001 "tenant ... has no default organization"）。
//	本分支是给旧 schema／边缘库的防御口径。
func TestResolveUserOrgWithDefault_UserWithoutOrgReturnsUserID(t *testing.T) {
	svc := &Service{}
	userID, orgID, err := svc.resolveUserOrgWithDefault(
		context.Background(),
		stubRowQuerier{row: stubUserOrgRow{userID: 42, orgID: 0}},
		"tenant-x", "alice",
	)
	require.Error(t, err, "orgID=0 必须返回错误")
	assert.Equal(t, 42, userID, "resolve 失败时仍须把已解析出的 userID 交还调用方")
	assert.Equal(t, 0, orgID)
}

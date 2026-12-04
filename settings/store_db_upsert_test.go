package settings

// store_db_upsert_test.go —— 平台级 Set 的原子 UPSERT 收口（2026-12-05 批判式审计轮 N2）。
//
// ★ 病（N2）：通用 Set 路径原先走 UPDATE→INSERT 两步，并发首次写同一 key
//   时两个请求都拿到 ErrNoRows、再都 INSERT ⇒ 第二个撞 settings_kv_key_unique
//   返回错误（数据不损坏，但首次并发写 500 一次）。同文件
//   sanitize.output_check_enabled 分支早已是原子 UPSERT ⇒ 通用路径对齐。
//
// ★ 本门钉三件事：
//   ① 写路径必须是**单条** INSERT ... ON CONFLICT (key) DO UPDATE（不再有
//     独立 UPDATE 语句 ⇒ pgxmock 按序匹配下，任何「先 UPDATE 后 INSERT」
//     的回归都会因 ExpectQuery 落空而红）；
//   ② 行已存在 ⇒ 返回旧值（prev_value 语义不变）；
//   ③ 行不存在 ⇒ 返回 nil（首写契约不变）、不报错。

import (
	"testing"

	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/require"
)

func registerPlatformSpecForUpsertTest(t *testing.T) {
	t.Helper()
	prev := Global
	reg := NewRegistry()
	for _, sp := range BillingDataPlaneSpecs() {
		reg.MustRegisterSpec(sp)
	}
	Global = reg
	t.Cleanup(func() { Global = prev })
}

func TestStoreDBSetUsesAtomicUpsertAndReturnsPreviousValue(t *testing.T) {
	registerPlatformSpecForUpsertTest(t)
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	const key = "billing.data_plane_enabled"
	mock.ExpectQuery(`INSERT INTO settings_kv[\s\S]*ON CONFLICT \(key\) DO UPDATE`).
		WithArgs(key, `false`, "bool", string(CategoryRateLimit)).
		WillReturnRows(mock.NewRows([]string{"prev_value"}).AddRow([]byte("true")))

	store := newStoreDBForTest(mock)
	prev, err := store.Set(ScopePlatform, key, false)
	require.NoError(t, err)
	require.JSONEq(t, `true`, string(prev))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestStoreDBSetUpsertFirstWriteReturnsNil(t *testing.T) {
	registerPlatformSpecForUpsertTest(t)
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mock.Close()

	const key = "billing.data_plane_enabled"
	// 首写：prev_value 为 NULL ⇒ 返回 (nil, nil)。
	mock.ExpectQuery(`INSERT INTO settings_kv[\s\S]*ON CONFLICT \(key\) DO UPDATE`).
		WithArgs(key, `true`, "bool", string(CategoryRateLimit)).
		WillReturnRows(mock.NewRows([]string{"prev_value"}).AddRow(nil))

	store := newStoreDBForTest(mock)
	prev, err := store.Set(ScopePlatform, key, true)
	require.NoError(t, err)
	require.Nil(t, prev)
	require.NoError(t, mock.ExpectationsWereMet())
}

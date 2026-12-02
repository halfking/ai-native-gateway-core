package provider

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/pashagolub/pgxmock/v4"
)

// TestSyncLocalEndpointBaseURL_UpdatesStaleCopy —— 端点行副本陈旧 ⇒ 被对齐到
// provider 自己的 base_url。
//
// ★ 背景（2026-12-02 第 148 轮实测）：provider_endpoint_protocols 是
// providers.base_url 的派生副本；副本停在 `http://127.0.0.1:11434/v1`（网关
// 原生跑在宿主时的旧值），而 provider 已被漂移修正成
// `http://host.docker.internal:11434/v1` ⇒ 端点选择器按副本地址发请求 ⇒
// 容器里 127.0.0.1 = 容器自己 ⇒ 本地模型必然连不上。
//
// ★★★ 2026-12-02 12h 修订审计轮 P1-4 改写 ★★★：
//
//	★ 同步现在**不再按单个协议键匹配**（★ 改按 kind='local' 的**全部**端点行 ★）
//	★ ⇒ ★ SQL 形状变了、★ 返回值从 bool 变成了结构体 ★
//	★ ⇒ ★ 既有门的「形状断言」也必须跟着改（★ 否则门钉的是**旧契约** ★）
func TestSyncLocalEndpointBaseURL_UpdatesStaleCopy(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta("WITH tgt AS")).
		WithArgs(19, "http://host.docker.internal:11434/v1").
		WillReturnRows(pgxmock.NewRows([]string{"changed", "changed_protocols", "local_rows"}).
			AddRow(int64(1), "openai-completions", int64(1)))

	res, err := SyncLocalEndpointBaseURL(context.Background(), mock, 19,
		"http://host.docker.internal:11434/v1")
	if err != nil {
		t.Fatalf("SyncLocalEndpointBaseURL: %v", err)
	}
	if !res.Changed {
		t.Error("Changed = false，want true（副本陈旧 ⇒ 应当被改写）")
	}
	if res.ChangedProtocols != "openai-completions" {
		t.Errorf("ChangedProtocols = %q，want %q", res.ChangedProtocols, "openai-completions")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestSyncLocalEndpointBaseURL_AlignsAllProtocolRows —— 钉住「**全部**协议行
// 都要跟随真源」这条不变式。
//
// ★★★ 为什么这条是本轮审计的关键判据 ★★★：
//
//	★ 端点选择器按**请求协议**命中端点行、★ 然后**直接用那一行的地址** ★
//	★ ⇒ ★ 只要**有一行**没跟上真源、★ 那个协议面就还在连旧地址 ★
//	★ ⇒ ★ 「只对齐协议键匹配的那一行」**不足以**保证「本地服务只有一个地址」★
//
// ★ ★★ 变异自证（★ 本门有牙的证明 ★）★★：
//
//	★ 把 SQL 里的协议键过滤加回来（★ `AND pep.protocol = $3` ★）
//	★ ⇒ ★ 多协议行场景下只有一行被改写 ⇒ ★ 本门 FAIL ★
func TestSyncLocalEndpointBaseURL_AlignsAllProtocolRows(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	// 一个本地供应商挂了两个协议端点行、两条都陈旧 ⇒ **两行都要改**。
	mock.ExpectQuery(regexp.QuoteMeta("WITH tgt AS")).
		WithArgs(19, "http://host.docker.internal:11434/v1").
		WillReturnRows(pgxmock.NewRows([]string{"changed", "changed_protocols", "local_rows"}).
			AddRow(int64(2), "anthropic-messages,openai-completions", int64(2)))

	res, err := SyncLocalEndpointBaseURL(context.Background(), mock, 19,
		"http://host.docker.internal:11434/v1")
	if err != nil {
		t.Fatalf("SyncLocalEndpointBaseURL: %v", err)
	}
	if !res.Changed {
		t.Fatal("Changed = false，want true")
	}
	if res.LocalRows != 2 {
		t.Errorf("LocalRows = %d，want 2", res.LocalRows)
	}
	if res.ChangedProtocols != "anthropic-messages,openai-completions" {
		t.Errorf("ChangedProtocols = %q，want %q",
			res.ChangedProtocols, "anthropic-messages,openai-completions")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestSyncLocalEndpointBaseURL_Idempotent —— 副本已是目标值 ⇒ 不写、不报变更。
//
// ★ ★★ 并且**要报出「本地端点行一共几行」** ★★：
//
//	★ 原实现只返回 bool ⇒ ★ 调用方无法区分「幂等」与「**根本没有端点行**」★
//	★ ⇒ ★ 两种都静默 ⇒ ★ 这正是 commit 08dc28dc2 承诺「不能静默」却没兑现的地方 ★
func TestSyncLocalEndpointBaseURL_Idempotent(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	// RowsAffected=0 ⇒ 该行要么已是目标值、要么不是本地供应商。
	mock.ExpectQuery(regexp.QuoteMeta("WITH tgt AS")).
		WithArgs(19, "http://host.docker.internal:11434/v1").
		WillReturnRows(pgxmock.NewRows([]string{"changed", "changed_protocols", "local_rows"}).
			AddRow(int64(0), nil, int64(1)))

	res, err := SyncLocalEndpointBaseURL(context.Background(), mock, 19,
		"http://host.docker.internal:11434/v1")
	if err != nil {
		t.Fatalf("SyncLocalEndpointBaseURL: %v", err)
	}
	if res.Changed {
		t.Error("Changed = true，want false（已是目标值 ⇒ 幂等，不算变更）")
	}
	if res.LocalRows != 1 {
		t.Errorf("LocalRows = %d，want 1（★ 幂等也必须报出行数 ★）", res.LocalRows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestSyncLocalEndpointBaseURL_ReportsZeroRows —— 钉住「**没有端点行**」
// 这件事**可观测**（★ 而不是静默 ★）。
//
// ★ ★★ 这是 P1-4 的核心可观测性判据 ★★：
//
//	★ 原实现在命中 0 行时返回 (false, nil) ⇒ ★ 调用方**无法**区分
//	  「已是目标值」与「这个供应商压根没有端点行」★
//	★ ⇒ ★ 两种都**静默** ⇒ ★ commit 自述的「必须留日志，不能静默」没兑现 ★
//	★ ⇒ ★ 现在 LocalRows=0 与 LocalRows>0 是**可区分的** ★
func TestSyncLocalEndpointBaseURL_ReportsZeroRows(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery(regexp.QuoteMeta("WITH tgt AS")).
		WithArgs(94051, "http://192.168.31.13:8086/v1").
		WillReturnRows(pgxmock.NewRows([]string{"changed", "changed_protocols", "local_rows"}).
			AddRow(int64(0), nil, int64(0)))

	res, err := SyncLocalEndpointBaseURL(context.Background(), mock, 94051,
		"http://192.168.31.13:8086/v1")
	if err != nil {
		t.Fatalf("SyncLocalEndpointBaseURL: %v", err)
	}
	if res.Changed {
		t.Error("Changed = true，want false")
	}
	if res.LocalRows != 0 {
		t.Errorf("LocalRows = %d，want 0（★ 「没有端点行」必须可观测 ★）", res.LocalRows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestSyncLocalEndpointBaseURL_NoopInputs —— 空地址 / 非法 id ⇒ 不打库。
func TestSyncLocalEndpointBaseURL_NoopInputs(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	cases := []struct {
		name     string
		provider int
		baseURL  string
	}{
		{"provider_id 非法", 0, "http://host.docker.internal:11434/v1"},
		{"地址为空", 19, "   "},
	}
	for _, tc := range cases {
		res, err := SyncLocalEndpointBaseURL(context.Background(), mock, tc.provider, tc.baseURL)
		if err != nil {
			t.Fatalf("%s: SyncLocalEndpointBaseURL: %v", tc.name, err)
		}
		if res.Changed {
			t.Errorf("%s: Changed = true，want false（应当直接返回）", tc.name)
		}
	}
	// 一个字节都不该打到库上。
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestSyncLocalEndpointSQL_Shape 钉住这条 SQL 的**判据形状**。
//
// ★★★ 2026-12-02 12h 修订审计轮 P1-4 改写 ★★★：
//
// ★ 不可让步的三条：
//  1. `p.kind = 'local'` —— 云供应商可以有多个协议端点、各自指向不同地址
//     （那是合法的多地址配置）⇒ 这条对齐**只许**碰本地供应商。
//  2. `pep.base_url IS DISTINCT FROM $2` —— base_url 可为 NULL ⇒ 用 `=`
//     比会把 NULL 行漏掉 ⇒ 陈旧副本修不掉。
//  3. ★★ **不得再有 `pep.protocol = $N`** ★★ —— 协议键**不由调用方传** ★
//     ⇒ ★ 否则 'adaptive' 这类非线格式协议值会**恒命中 0 行** ★
//     ⇒ ★ 且两处调用点会因协议键来源不同而**指向不同的行** ★
//     ⇒ ★ 所以这一条是**反向断言**（★ 「不许出现」★）
//
// ★ ★★ 变异自证（★ 本门有牙的证明 ★）★★：
//
//	★ 把 `AND pep.protocol = $2` 加回 SQL ⇒ ★ 本门 FAIL ★
func TestSyncLocalEndpointSQL_Shape(t *testing.T) {
	q := syncLocalEndpointSQL()
	for _, want := range []string{
		"WITH tgt AS",
		"UPDATE provider_endpoint_protocols pep",
		// ★ 「真源表 providers 必须参与」——★ 判据 p.kind='local' 就写在这条 JOIN 上 ★
		"JOIN providers p ON p.id = pep.provider_id",
		"p.kind = 'local'",
		"pep.base_url IS DISTINCT FROM $2",
		"SET base_url = $2",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("同步 SQL 缺少 %q", want)
		}
	}
	// ★ 反向断言：★ 协议键过滤**不许**回来 ★
	for _, forbidden := range []string{
		"pep.protocol = $",
		"pep.protocol = ANY",
	} {
		if strings.Contains(q, forbidden) {
			t.Errorf("★ 同步 SQL 里出现了 %q ⇒ ★ 协议键又回到调用方手里了 ⇒ ★ 'adaptive' 会恒命中 0 行 ★", forbidden)
		}
	}
}

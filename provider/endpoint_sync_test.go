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
func TestSyncLocalEndpointBaseURL_UpdatesStaleCopy(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectExec(regexp.QuoteMeta("UPDATE provider_endpoint_protocols pep")).
		WithArgs(19, "openai-completions", "http://host.docker.internal:11434/v1").
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))

	changed, err := SyncLocalEndpointBaseURL(context.Background(), mock, 19,
		"openai-completions", "http://host.docker.internal:11434/v1")
	if err != nil {
		t.Fatalf("SyncLocalEndpointBaseURL: %v", err)
	}
	if !changed {
		t.Error("changed = false，want true（副本陈旧 ⇒ 应当被改写）")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestSyncLocalEndpointBaseURL_Idempotent —— 副本已是目标值 ⇒ 不写、不报变更。
func TestSyncLocalEndpointBaseURL_Idempotent(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	// RowsAffected=0 ⇒ 该行要么已是目标值、要么不是本地供应商。
	mock.ExpectExec(regexp.QuoteMeta("UPDATE provider_endpoint_protocols pep")).
		WithArgs(19, "openai-completions", "http://host.docker.internal:11434/v1").
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	changed, err := SyncLocalEndpointBaseURL(context.Background(), mock, 19,
		"openai-completions", "http://host.docker.internal:11434/v1")
	if err != nil {
		t.Fatalf("SyncLocalEndpointBaseURL: %v", err)
	}
	if changed {
		t.Error("changed = true，want false（已是目标值 ⇒ 幂等，不算变更）")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestSyncLocalEndpointBaseURL_NoopInputs —— 空协议 / 空地址 / 非法 id ⇒ 不打库。
func TestSyncLocalEndpointBaseURL_NoopInputs(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	cases := []struct {
		name     string
		provider int
		protocol string
		baseURL  string
	}{
		{"provider_id 非法", 0, "openai-completions", "http://host.docker.internal:11434/v1"},
		{"协议为空", 19, "  ", "http://host.docker.internal:11434/v1"},
		{"地址为空", 19, "openai-completions", "   "},
	}
	for _, tc := range cases {
		changed, err := SyncLocalEndpointBaseURL(context.Background(), mock, tc.provider, tc.protocol, tc.baseURL)
		if err != nil {
			t.Fatalf("%s: SyncLocalEndpointBaseURL: %v", tc.name, err)
		}
		if changed {
			t.Errorf("%s: changed = true，want false（应当直接返回）", tc.name)
		}
	}
	// 一个字节都不该打到库上。
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestSyncLocalEndpointSQL_Shape 钉住这条 SQL 的**判据形状**。
//
// ★ 两条不可让步：
//  1. `p.kind = 'local'` —— 云供应商可以有多个协议端点、各自指向不同地址
//     （那是合法的多地址配置）⇒ 这条对齐**只许**碰本地供应商。
//  2. `pep.base_url IS DISTINCT FROM $3` —— base_url 可为 NULL ⇒ 用 `=`
//     比会把 NULL 行漏掉 ⇒ 陈旧副本修不掉。
func TestSyncLocalEndpointSQL_Shape(t *testing.T) {
	q := syncLocalEndpointSQL()
	for _, want := range []string{
		"UPDATE provider_endpoint_protocols pep",
		"FROM providers p",
		"p.kind = 'local'",
		"pep.protocol = $2",
		"pep.base_url IS DISTINCT FROM $3",
		"SET base_url = $3",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("同步 SQL 缺少 %q", want)
		}
	}
}

package bg

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/localservice"
	"github.com/pashagolub/pgxmock/v4"
)

// localCatalogRows 是「本地目录里的一条 kind='local' 条目」（ollama）。
//
// ★ 列与 `localservice.LoadCatalog` 的 SELECT **逐字对齐**（★ 本轮给 SELECT 加了一列
// base_url_template ★）⇒ ★ 少一列 ⇒ ★ pgxmock 直接报「incorrect argument number 6 for
// columns 5」★ ⇒ ★ 而那会让本文件的两条用例**假红**（★ 红的不是实现、★ 是夹具与
// `LoadCatalog` 脱节 ★）★★
func localCatalogRows() *pgxmock.Rows {
	return pgxmock.NewRows([]string{"code", "display_name", "protocol", "models_endpoint_template", "base_url_template", "capabilities"}).
		AddRow("ollama", "Ollama", "openai-completions", "/models", "http://{host}:{port}/v1",
			`{"hosting_type":"ollama","default_port":11434,"start_hint":"ollama serve"}`)
}

// TestLocalServiceWorkerRegistersDetectedService —— 扫到的服务必须**真的**被
// 写成供应商（供应商 id ＋ 占位凭据 id 都要有）。
func TestLocalServiceWorkerRegistersDetectedService(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("SELECT code").
		WillReturnRows(localCatalogRows())
	mock.ExpectQuery("SELECT id, COALESCE").
		WithArgs("ollama").
		WillReturnError(pgx.ErrNoRows)
	mock.ExpectQuery("INSERT INTO providers").
		WithArgs("ollama", "Ollama", "ollama", "openai-completions", "http://host.docker.internal:11434/v1").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(42))
	mock.ExpectQuery("INSERT INTO credentials").
		WithArgs(42, pgxmock.AnyArg()).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(7))

	triggered := 0
	w := NewLocalServiceWorker(mock, LocalServiceWorkerOptions{
		Interval: 5,
		Trigger: func(ctx context.Context, providerID int) error {
			triggered++
			if providerID != 42 {
				t.Errorf("trigger provider_id = %d，want 42", providerID)
			}
			return nil
		},
	})
	w.SetScan(func(ctx context.Context, hosts []string, ports []int) localservice.ScanReport {
		return localservice.ScanReport{Services: []localservice.Service{{
			Kind:    localservice.KindOllama,
			RootURL: "http://host.docker.internal:11434",
			BaseURL: "http://host.docker.internal:11434/v1",
			Host:    "host.docker.internal",
			Port:    11434,
			Models:  []string{"qwen3.5-4b"},
		}}}
	})

	if err := w.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	status := w.Status()
	if got := status["found"].(int); got != 1 {
		t.Errorf("found = %d，want 1", got)
	}
	if got := status["registered"].(int); got != 1 {
		t.Errorf("registered = %d，want 1", got)
	}
	if triggered != 1 {
		t.Errorf("trigger 调用 %d 次，want 1", triggered)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestLocalServiceWorkerSkipsUnknownKind —— 认不出家数 ⇒ 跳过（不写供应商）。
func TestLocalServiceWorkerSkipsUnknownKind(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("SELECT code").
		WillReturnRows(localCatalogRows())

	w := NewLocalServiceWorker(mock, LocalServiceWorkerOptions{Interval: 5})
	w.SetScan(func(ctx context.Context, hosts []string, ports []int) localservice.ScanReport {
		return localservice.ScanReport{Services: []localservice.Service{{
			Kind:    localservice.KindOpenAICompat,
			RootURL: "http://127.0.0.1:9999",
			BaseURL: "http://127.0.0.1:9999/v1",
		}}}
	})

	if err := w.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	status := w.Status()
	if got := status["registered"].(int); got != 0 {
		t.Errorf("registered = %d，want 0（认不出家数 ⇒ 不该注册）", got)
	}
	if got := status["skipped"].(int); got != 1 {
		t.Errorf("skipped = %d，want 1", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("不该有 DB 期望被触发：%v", err)
	}
}

// TestLocalServiceWorkerDisabledWhenIntervalNotPositive —— interval<=0 ⇒ 不启动
// （关掉周期扫描的开关必须真的关得掉）。
func TestLocalServiceWorkerDisabledWhenIntervalNotPositive(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	w := NewLocalServiceWorker(mock, LocalServiceWorkerOptions{Interval: 0})
	w.Start(context.Background())
	if w.Started() {
		t.Error("interval<=0 时不得启动")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("不该有 DB 期望被触发：%v", err)
	}
}

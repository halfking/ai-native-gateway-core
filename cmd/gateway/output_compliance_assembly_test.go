package main

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/kaixuan/llm-gateway-go/domains/streaming"
)

// R-L493-1 收口：输出合规两处装配点在 outputcompliance.NewChecker(db) 失败时
// 必须把失败作为 error 上报（default 画像由调用方沿用既有降级；Bank 画像由
// bankOutputComplianceStartupError 转拒启）。
func TestBuildOutputComplianceInterceptor_ReportsAssemblyFailure(t *testing.T) {
	t.Run("nil db is explicit disable", func(t *testing.T) {
		hook, err := buildOutputComplianceInterceptor(nil)
		if hook != nil || err != nil {
			t.Fatalf("nil db must be explicit disable (nil, nil), got (%v, %v)", hook, err)
		}
	})

	t.Run("checker init failure returns nil hook and error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectQuery("FROM pii_patterns").WillReturnError(errors.New("db down"))
		hook, gotErr := buildOutputComplianceInterceptor(db)
		if hook != nil {
			t.Fatalf("failed checker must not produce a hook, got %#v", hook)
		}
		if gotErr == nil {
			t.Fatal("checker init failure must be reported as error")
		}
		if !strings.Contains(gotErr.Error(), "output compliance interceptor init failed") ||
			!strings.Contains(gotErr.Error(), "db down") {
			t.Fatalf("error = %q, want wrapper + cause", gotErr.Error())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("healthy db builds hook without error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectQuery("FROM pii_patterns").WillReturnRows(sqlmock.NewRows([]string{
			"id", "pattern_name", "pattern_type", "regex_pattern", "description", "enabled", "severity", "redact_format",
		}))
		mock.ExpectQuery("FROM toxic_keywords").WillReturnRows(sqlmock.NewRows([]string{
			"id", "keyword", "category", "severity", "language", "enabled",
		}))
		hook, gotErr := buildOutputComplianceInterceptor(db)
		if gotErr != nil {
			t.Fatalf("healthy db must not report error: %v", gotErr)
		}
		if hook == nil {
			t.Fatal("healthy db must produce a hook")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestBuildRedactBodyWithContextFn_ReportsAssemblyFailure(t *testing.T) {
	t.Run("nil db is explicit disable", func(t *testing.T) {
		fn, err := buildRedactBodyWithContextFn(nil)
		if fn != nil || err != nil {
			t.Fatalf("nil db must be explicit disable (nil, nil), got fnNil=%v err=%v", fn == nil, err)
		}
	})

	t.Run("checker init failure returns nil redactor and error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectQuery("FROM pii_patterns").WillReturnError(errors.New("db down"))
		fn, gotErr := buildRedactBodyWithContextFn(db)
		if fn != nil {
			t.Fatal("failed checker must not produce a write-time redactor")
		}
		if gotErr == nil {
			t.Fatal("checker init failure must be reported as error")
		}
		if !strings.Contains(gotErr.Error(), "write-time redactor init failed") ||
			!strings.Contains(gotErr.Error(), "db down") {
			t.Fatalf("error = %q, want wrapper + cause", gotErr.Error())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("healthy db builds redactor without error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectQuery("FROM pii_patterns").WillReturnRows(sqlmock.NewRows([]string{
			"id", "pattern_name", "pattern_type", "regex_pattern", "description", "enabled", "severity", "redact_format",
		}))
		mock.ExpectQuery("FROM toxic_keywords").WillReturnRows(sqlmock.NewRows([]string{
			"id", "keyword", "category", "severity", "language", "enabled",
		}))
		fn, gotErr := buildRedactBodyWithContextFn(db)
		if gotErr != nil {
			t.Fatalf("healthy db must not report error: %v", gotErr)
		}
		if fn == nil {
			t.Fatal("healthy db must produce a write-time redactor")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

// initGoalControl 必须把响应侧输出合规拦截器的装配失败返回给 main（而不是
// 内部吞掉只留 WARN），同时保持默认链仍可安装（失败时省略 ocHook）。
func TestInitGoalControl_ReportsOutputComplianceFailure(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("FROM pii_patterns").WillReturnError(errors.New("db down"))

	handler := streaming.NewChatHandler(nil, nil, nil, nil, nil, nil)
	gotErr := initGoalControl(db, handler)
	if gotErr == nil {
		t.Fatal("initGoalControl must surface output compliance assembly failure")
	}
	if !strings.Contains(gotErr.Error(), "output compliance interceptor init failed") {
		t.Fatalf("error = %q, want output compliance wrapper", gotErr.Error())
	}
	chain := handler.ResponseInterceptorForWire()
	if chain == nil {
		t.Fatal("default interceptor chain must still be installed when ocHook fails")
	}
	if hasOutputComplianceInterceptor(chain.ListInterceptors()) {
		t.Fatal("failed ocHook must be omitted from the chain")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 编译期锚：buildRedactBodyFn 仍为旧的 compatibility wrapper（error 降级为 nil）。
var _ func(*sql.DB) func([]byte, string, string) []byte = buildRedactBodyFn

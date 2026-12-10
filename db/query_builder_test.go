package db

import (
	"strings"
	"testing"
)

func TestQueryFilter_Validate(t *testing.T) {
	tests := []struct {
		name    string
		filter  QueryFilter
		wantErr bool
	}{
		{
			name: "valid filter",
			filter: QueryFilter{
				Column:   "user_id",
				Operator: "=",
				Value:    123,
			},
			wantErr: false,
		},
		{
			name: "invalid column name (SQL injection attempt)",
			filter: QueryFilter{
				Column:   "user_id; DROP TABLE users--",
				Operator: "=",
				Value:    123,
			},
			wantErr: true,
		},
		{
			name: "invalid operator",
			filter: QueryFilter{
				Column:   "user_id",
				Operator: "UNION SELECT",
				Value:    123,
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.filter.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("QueryFilter.Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestQueryBuilder_AddFilter(t *testing.T) {
	qb := NewQueryBuilder("users")

	// Valid filter
	err := qb.AddFilter("user_id", "=", 123)
	if err != nil {
		t.Errorf("AddFilter() with valid column failed: %v", err)
	}

	// Invalid column (SQL injection attempt)
	err = qb.AddFilter("'; DROP TABLE users--", "=", 123)
	if err == nil {
		t.Error("AddFilter() should reject invalid column names")
	}
}

func TestQueryBuilder_BuildQuery(t *testing.T) {
	tests := []struct {
		name      string
		buildFunc func() *QueryBuilder
		wantSQL   string
		wantArgs  int
		wantErr   bool
	}{
		{
			name: "simple query",
			buildFunc: func() *QueryBuilder {
				qb := NewQueryBuilder("users")
				_ = qb.AddFilter("user_id", "=", 123)
				return qb
			},
			wantSQL:  "SELECT * FROM users WHERE user_id = ?",
			wantArgs: 1,
			wantErr:  false,
		},
		{
			name: "query with order by and limit",
			buildFunc: func() *QueryBuilder {
				qb := NewQueryBuilder("users")
				_ = qb.AddFilter("status", "=", "active")
				_ = qb.SetOrderBy("created_at", true)
				qb.SetLimit(10)
				return qb
			},
			wantSQL:  "SELECT * FROM users WHERE status = ? ORDER BY created_at DESC LIMIT 10",
			wantArgs: 1,
			wantErr:  false,
		},
		{
			name: "query with multiple filters",
			buildFunc: func() *QueryBuilder {
				qb := NewQueryBuilder("requests")
				_ = qb.AddFilter("tenant_id", "=", 456)
				_ = qb.AddFilter("status_code", ">=", 200)
				_ = qb.AddFilter("status_code", "<", 300)
				return qb
			},
			wantSQL:  "SELECT * FROM requests WHERE tenant_id = ? AND status_code >= ? AND status_code < ?",
			wantArgs: 3,
			wantErr:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := tt.buildFunc()
			sql, args, err := qb.BuildQuery()

			if (err != nil) != tt.wantErr {
				t.Errorf("BuildQuery() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if sql != tt.wantSQL {
				t.Errorf("BuildQuery() SQL = %v, want %v", sql, tt.wantSQL)
			}

			if len(args) != tt.wantArgs {
				t.Errorf("BuildQuery() args count = %v, want %v", len(args), tt.wantArgs)
			}
		})
	}
}

func TestQueryBuilder_BuildCountQuery(t *testing.T) {
	qb := NewQueryBuilder("users")
	_ = qb.AddFilter("status", "=", "active")

	sql, args, err := qb.BuildCountQuery()
	if err != nil {
		t.Fatalf("BuildCountQuery() error = %v", err)
	}

	expectedSQL := "SELECT COUNT(*) FROM users WHERE status = ?"
	if sql != expectedSQL {
		t.Errorf("BuildCountQuery() SQL = %v, want %v", sql, expectedSQL)
	}

	if len(args) != 1 {
		t.Errorf("BuildCountQuery() args count = %v, want 1", len(args))
	}
}

func TestQueryBuilder_SQLInjectionPrevention(t *testing.T) {
	tests := []struct {
		name       string
		malicious  string
		shouldFail bool
	}{
		{
			name:       "SQL comment injection",
			malicious:  "user_id--",
			shouldFail: true,
		},
		{
			name:       "UNION injection",
			malicious:  "user_id UNION SELECT",
			shouldFail: true,
		},
		{
			name:       "DROP TABLE injection",
			malicious:  "user_id; DROP TABLE users",
			shouldFail: true,
		},
		{
			name:       "valid column",
			malicious:  "user_id",
			shouldFail: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			qb := NewQueryBuilder("users")
			err := qb.AddFilter(tt.malicious, "=", "test")

			if tt.shouldFail && err == nil {
				t.Error("Expected SQL injection attempt to be blocked")
			}
			if !tt.shouldFail && err != nil {
				t.Errorf("Valid column was rejected: %v", err)
			}
		})
	}
}

func TestQueryBuilder_SetLimit(t *testing.T) {
	qb := NewQueryBuilder("users")

	// Valid limit
	qb.SetLimit(100)
	if qb.limit != 100 {
		t.Errorf("SetLimit(100) = %v, want 100", qb.limit)
	}

	// Exceeds max limit (should be capped at 1000)
	qb.SetLimit(5000)
	if qb.limit != 100 { // Should not change from previous valid value
		t.Errorf("SetLimit(5000) should not exceed 1000")
	}

	// Set to valid high limit
	qb.SetLimit(1000)
	if qb.limit != 1000 {
		t.Errorf("SetLimit(1000) = %v, want 1000", qb.limit)
	}
}

func TestAllowedColumns_Coverage(t *testing.T) {
	// Verify critical columns are in the whitelist
	criticalColumns := []string{
		"id", "user_id", "tenant_id", "api_key_id",
		"created_at", "updated_at",
	}

	for _, col := range criticalColumns {
		if !AllowedColumns[col] {
			t.Errorf("Critical column %s is not in AllowedColumns", col)
		}
	}
}

func TestAllowedOperators_Coverage(t *testing.T) {
	// Verify safe operators are allowed
	safeOperators := []string{"=", "!=", ">", "<", ">=", "<=", "LIKE"}

	for _, op := range safeOperators {
		if !AllowedOperators[op] {
			t.Errorf("Safe operator %s is not in AllowedOperators", op)
		}
	}

	// Verify dangerous patterns are not allowed
	dangerousPatterns := []string{"UNION", "DROP", "DELETE", "INSERT", "UPDATE", "--", "/*"}

	for _, pattern := range dangerousPatterns {
		if AllowedOperators[pattern] {
			t.Errorf("Dangerous pattern %s should not be in AllowedOperators", pattern)
		}
	}
}

func TestQueryBuilder_ParameterizedQuery(t *testing.T) {
	qb := NewQueryBuilder("users")
	_ = qb.AddFilter("username", "=", "admin' OR '1'='1")

	sql, args, err := qb.BuildQuery()
	if err != nil {
		t.Fatalf("BuildQuery() error = %v", err)
	}

	// Verify that the malicious value is in args (parameterized), not in SQL string
	if strings.Contains(sql, "admin") {
		t.Error("SQL query contains user input directly - parameterization failed")
	}

	if len(args) != 1 {
		t.Errorf("Expected 1 arg, got %d", len(args))
	}

	if args[0] != "admin' OR '1'='1" {
		t.Errorf("Parameter value was modified: %v", args[0])
	}
}

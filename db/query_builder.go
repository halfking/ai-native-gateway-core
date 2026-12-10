package db

import (
	"fmt"
	"strings"
)

// AllowedColumns defines the whitelist of column names allowed in dynamic queries
// This whitelist prevents SQL injection attacks by ensuring only predefined columns can be used
var AllowedColumns = map[string]bool{
	// Common fields
	"id":         true,
	"created_at": true,
	"updated_at": true,
	"deleted_at": true,
	
	// User related
	"user_id":  true,
	"username": true,
	"email":    true,
	"role":     true,
	"status":   true,
	
	// Tenant related
	"tenant_id":   true,
	"tenant_name": true,
	
	// Model related
	"model_id":   true,
	"model_name": true,
	"provider":   true,
	
	// API key related
	"api_key_id": true,
	"key_name":   true,
	
	// Request log related
	"request_id":    true,
	"method":        true,
	"path":          true,
	"status_code":   true,
	"response_time": true,
	"tokens_used":   true,
	"cost":          true,
	
	// Quota related
	"quota_id":    true,
	"quota_limit": true,
	"quota_used":  true,
	"reset_at":    true,
}

// AllowedOperators defines the whitelist of SQL operators allowed in queries
var AllowedOperators = map[string]bool{
	"=":      true,
	"!=":     true,
	">":      true,
	"<":      true,
	">=":     true,
	"<=":     true,
	"LIKE":   true,
	"IN":     true,
	"IS":     true,
	"IS NOT": true,
}

// QueryFilter represents a query filter condition
type QueryFilter struct {
	Column   string
	Operator string
	Value    interface{}
}

// Validate validates that the query filter is safe to use
func (qf *QueryFilter) Validate() error {
	// Validate column name
	if !AllowedColumns[qf.Column] {
		return fmt.Errorf("invalid column name: %s", qf.Column)
	}
	
	// Validate operator
	upperOp := strings.ToUpper(qf.Operator)
	if !AllowedOperators[upperOp] {
		return fmt.Errorf("invalid operator: %s", qf.Operator)
	}
	
	return nil
}

// QueryBuilder provides a safe way to build SQL queries with parameterization
type QueryBuilder struct {
	table   string
	filters []QueryFilter
	orderBy string
	limit   int
	offset  int
}

// NewQueryBuilder creates a new query builder instance
func NewQueryBuilder(table string) *QueryBuilder {
	return &QueryBuilder{
		table:   table,
		filters: make([]QueryFilter, 0),
	}
}

// AddFilter adds a filter condition with validation
func (qb *QueryBuilder) AddFilter(column, operator string, value interface{}) error {
	filter := QueryFilter{
		Column:   column,
		Operator: operator,
		Value:    value,
	}
	
	if err := filter.Validate(); err != nil {
		return err
	}
	
	qb.filters = append(qb.filters, filter)
	return nil
}

// SetOrderBy sets the order by column with validation
func (qb *QueryBuilder) SetOrderBy(column string, desc bool) error {
	if !AllowedColumns[column] {
		return fmt.Errorf("invalid order by column: %s", column)
	}
	
	qb.orderBy = column
	if desc {
		qb.orderBy += " DESC"
	}
	return nil
}

// SetLimit sets the query limit (capped at 1000)
func (qb *QueryBuilder) SetLimit(limit int) {
	if limit > 0 && limit <= 1000 {
		qb.limit = limit
	}
}

// SetOffset sets the query offset
func (qb *QueryBuilder) SetOffset(offset int) {
	if offset >= 0 {
		qb.offset = offset
	}
}

// BuildQuery constructs a safe parameterized SQL query
// Returns: (SQL string, parameter array, error)
func (qb *QueryBuilder) BuildQuery() (string, []interface{}, error) {
	if qb.table == "" {
		return "", nil, fmt.Errorf("table name is required")
	}
	
	query := fmt.Sprintf("SELECT * FROM %s", qb.table)
	args := make([]interface{}, 0)
	
	// Build WHERE clause
	if len(qb.filters) > 0 {
		whereClauses := make([]string, 0, len(qb.filters))
		for _, filter := range qb.filters {
			// Use parameterized queries to prevent SQL injection
			whereClauses = append(whereClauses, fmt.Sprintf("%s %s ?", filter.Column, filter.Operator))
			args = append(args, filter.Value)
		}
		query += " WHERE " + strings.Join(whereClauses, " AND ")
	}
	
	// Add ORDER BY
	if qb.orderBy != "" {
		query += " ORDER BY " + qb.orderBy
	}
	
	// Add LIMIT
	if qb.limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", qb.limit)
	}
	
	// Add OFFSET
	if qb.offset > 0 {
		query += fmt.Sprintf(" OFFSET %d", qb.offset)
	}
	
	return query, args, nil
}

// BuildCountQuery constructs a count query
func (qb *QueryBuilder) BuildCountQuery() (string, []interface{}, error) {
	if qb.table == "" {
		return "", nil, fmt.Errorf("table name is required")
	}
	
	query := fmt.Sprintf("SELECT COUNT(*) FROM %s", qb.table)
	args := make([]interface{}, 0)
	
	// Build WHERE clause
	if len(qb.filters) > 0 {
		whereClauses := make([]string, 0, len(qb.filters))
		for _, filter := range qb.filters {
			whereClauses = append(whereClauses, fmt.Sprintf("%s %s ?", filter.Column, filter.Operator))
			args = append(args, filter.Value)
		}
		query += " WHERE " + strings.Join(whereClauses, " AND ")
	}
	
	return query, args, nil
}

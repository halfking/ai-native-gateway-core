package bootstrap

import (
	"context"
	"database/sql"
)

type DatabaseStage struct {
	configResult *ConfigResult
	db           *sql.DB
}

func NewDatabaseStage(configResult *ConfigResult) *DatabaseStage {
	return &DatabaseStage{configResult: configResult}
}

func (s *DatabaseStage) Name() string { return "Database" }

func (s *DatabaseStage) Initialize(ctx context.Context) error {
	// TODO: Phase 2.2 - 从 main() 提取数据库初始化逻辑
	return nil
}

func (s *DatabaseStage) Cleanup(ctx context.Context) error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// DB returns the initialized database connection.
func (s *DatabaseStage) DB() *sql.DB {
	return s.db
}

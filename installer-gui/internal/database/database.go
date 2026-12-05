package database

import (
	"database/sql"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Config 数据库配置
type Config struct {
	DBPath      string
	AdminUser   string
	AdminPass   string
	AdminEmail  string
}

// Initialize 初始化数据库
func Initialize(cfg *Config) error {
	// 创建数据库目录
	dbDir := filepath.Dir(cfg.DBPath)
	if err := os.MkdirAll(dbDir, 0755); err != nil {
		return fmt.Errorf("创建数据库目录失败: %w", err)
	}

	// 打开数据库连接
	db, err := sql.Open("sqlite3", cfg.DBPath)
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer db.Close()

	// 测试连接
	if err := db.Ping(); err != nil {
		return fmt.Errorf("数据库连接测试失败: %w", err)
	}

	// 应用迁移
	if err := applyMigrations(db); err != nil {
		return fmt.Errorf("应用数据库迁移失败: %w", err)
	}

	// 创建管理员账号
	if err := createAdminUser(db, cfg); err != nil {
		return fmt.Errorf("创建管理员账号失败: %w", err)
	}

	// 导入种子数据
	if err := importSeedData(db); err != nil {
		return fmt.Errorf("导入种子数据失败: %w", err)
	}

	return nil
}

// applyMigrations 应用数据库迁移
func applyMigrations(db *sql.DB) error {
	// 创建迁移记录表
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		return fmt.Errorf("创建迁移记录表失败: %w", err)
	}

	// 读取所有迁移文件
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("读取迁移目录失败: %w", err)
	}

	// 按文件名排序
	var migrationFiles []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			migrationFiles = append(migrationFiles, entry.Name())
		}
	}
	sort.Strings(migrationFiles)

	// 应用每个迁移
	for i, filename := range migrationFiles {
		// 检查是否已应用
		var count int
		err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version = ?", filename).Scan(&count)
		if err != nil {
			return fmt.Errorf("检查迁移状态失败: %w", err)
		}

		if count > 0 {
			continue // 已应用，跳过
		}

		// 读取 SQL 文件
		sqlBytes, err := migrations.ReadFile("migrations/" + filename)
		if err != nil {
			return fmt.Errorf("读取迁移文件 %s 失败: %w", filename, err)
		}

		// 执行 SQL
		_, err = db.Exec(string(sqlBytes))
		if err != nil {
			return fmt.Errorf("执行迁移 %s 失败: %w", filename, err)
		}

		// 记录已应用
		_, err = db.Exec("INSERT INTO schema_migrations (version) VALUES (?)", filename)
		if err != nil {
			return fmt.Errorf("记录迁移状态失败: %w", err)
		}

		fmt.Printf("✓ 应用迁移: %s (%d/%d)\n", filename, i+1, len(migrationFiles))
	}

	return nil
}

// createAdminUser 创建管理员账号
func createAdminUser(db *sql.DB, cfg *Config) error {
	// 检查管理员是否已存在
	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", cfg.AdminUser).Scan(&count)
	if err != nil {
		// users 表可能还不存在，先创建基础表
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS users (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				username TEXT UNIQUE NOT NULL,
				password_hash TEXT NOT NULL,
				email TEXT,
				role TEXT DEFAULT 'user',
				created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
				updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
			)
		`)
		if err != nil {
			return fmt.Errorf("创建用户表失败: %w", err)
		}
	}

	if count > 0 {
		fmt.Printf("✓ 管理员账号已存在: %s\n", cfg.AdminUser)
		return nil
	}

	// 简单的密码哈希（生产环境应使用 bcrypt）
	passwordHash := hashPassword(cfg.AdminPass)

	// 插入管理员账号
	_, err = db.Exec(`
		INSERT INTO users (username, password_hash, email, role)
		VALUES (?, ?, ?, 'admin')
	`, cfg.AdminUser, passwordHash, cfg.AdminEmail)
	if err != nil {
		return fmt.Errorf("插入管理员账号失败: %w", err)
	}

	fmt.Printf("✓ 创建管理员账号: %s\n", cfg.AdminUser)
	return nil
}

// importSeedData 导入种子数据
func importSeedData(db *sql.DB) error {
	// 创建配置表
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS system_config (
			key TEXT PRIMARY KEY,
			value TEXT,
			description TEXT,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		return fmt.Errorf("创建配置表失败: %w", err)
	}

	// 插入默认配置
	seedConfigs := map[string]string{
		"app.name":    "LLM Gateway",
		"app.version": "v2.6.20",
		"app.mode":    "lite",
	}

	for key, value := range seedConfigs {
		_, err = db.Exec(`
			INSERT OR IGNORE INTO system_config (key, value, description)
			VALUES (?, ?, ?)
		`, key, value, fmt.Sprintf("System configuration: %s", key))
		if err != nil {
			return fmt.Errorf("插入配置 %s 失败: %w", key, err)
		}
	}

	fmt.Printf("✓ 导入种子数据完成\n")
	return nil
}

// hashPassword 简单的密码哈希（示例，生产环境应使用 bcrypt）
func hashPassword(password string) string {
	// TODO: 在生产环境中使用 golang.org/x/crypto/bcrypt
	return fmt.Sprintf("HASH(%s)", password)
}

// Verify 验证数据库状态
func Verify(dbPath string) error {
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer db.Close()

	// 检查关键表
	tables := []string{"schema_migrations", "users", "system_config"}
	for _, table := range tables {
		var count int
		err := db.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s", table)).Scan(&count)
		if err != nil {
			return fmt.Errorf("表 %s 不存在或查询失败: %w", table, err)
		}
	}

	return nil
}

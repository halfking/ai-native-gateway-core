package database

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// ★ 驱动名 ★
//
// modernc.org/sqlite 注册的驱动名是 **sqlite**（★ 不是 sqlite3 ★）——
// sqlite3 那个名字属于 cgo 版 mattn/go-sqlite3，本仓用的是 modernc（纯 Go）。
// ⇒ 写错驱动名时 sql.Open 不会立刻报错，而是**运行期**才抛
// 「sql: unknown driver "sqlite3" (forgotten import?)」，
// 而本模块的错误全在 Initialize/Verify 里 ⇒ 整个 installer-gui 的数据库层**一次都跑不起来**。
// ⇒ 故此处把驱动名收敛成一个常量，避免同一处写错两次。
const sqliteDriver = "sqlite"

// ★ 口令哈希参数 ★
// ★ 迭代次数取 210000（对齐 OWASP 对 PBKDF2-HMAC-SHA256 的建议量级）★
// ★ 随机盐 16 字节、派生密钥 32 字节 ★
const (
	pbkdf2Iterations = 210000
	pbkdf2SaltLen    = 16
	pbkdf2KeyLen     = 32
	pbkdf2Prefix     = "pbkdf2-sha256"
)

// Config 数据库配置
type Config struct {
	DBPath     string
	AdminUser  string
	AdminPass  string
	AdminEmail string
}

// Initialize 初始化数据库
func Initialize(cfg *Config) error {
	// 创建数据库目录
	dbDir := filepath.Dir(cfg.DBPath)
	if err := os.MkdirAll(dbDir, 0755); err != nil {
		return fmt.Errorf("创建数据库目录失败: %w", err)
	}

	// 打开数据库连接
	db, err := sql.Open(sqliteDriver, cfg.DBPath)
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
//
// ★ 迁移与「版本登记」必须**同一个事务** ★
//
// 为什么：原实现是两次独立 Exec —— ① 执行迁移文件 ② 往 schema_migrations 插版本行。
// ⇒ 若 ① 成功而 ② 失败（磁盘满 / 进程被杀 / 并发实例同时启动），
//
//	下次启动会**重新执行**同一份迁移 ⇒
//	· 迁移本身幂等（IF NOT EXISTS / ON CONFLICT）⇒ 侥幸没事；
//	· 迁移**不幂等**（带 INSERT/UPDATE/ALTER）⇒ 直接写坏数据。
//
// ⇒ 而本仓的迁移文件里**已经有** CREATE INDEX / INSERT 这类非幂等语句，
//
//	⇒ 「侥幸没事」不成立 ⇒ 必须事务化。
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

		// ★ 迁移本体与版本登记放在**同一个事务**里 ★
		// ⇒ 要么都成、要么都回滚 ⇒ 不会留下「迁移已生效但版本没登记」的中间态。
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("开启迁移事务失败(%s): %w", filename, err)
		}
		if _, err = tx.Exec(string(sqlBytes)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("执行迁移 %s 失败: %w", filename, err)
		}
		if _, err = tx.Exec("INSERT INTO schema_migrations (version) VALUES (?)", filename); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("记录迁移状态失败(%s): %w", filename, err)
		}
		if err = tx.Commit(); err != nil {
			return fmt.Errorf("提交迁移事务失败(%s): %w", filename, err)
		}

		fmt.Printf("✓ 应用迁移: %s (%d/%d)\n", filename, i+1, len(migrationFiles))
	}

	return nil
}

// createAdminUser 创建管理员账号
func createAdminUser(db *sql.DB, cfg *Config) error {
	// ★ 查 users 表是否已存在 ★
	// ★ 原实现把**任何**查询错误都当成「users 表可能还不存在」★
	// ⇒ 而真实故障（数据库损坏 / 权限不足 / 锁超时）也会走进建表分支 ⇒
	//   接着报一个**误导性**的「插入管理员账号失败」⇒ 真因被埋掉。
	// ⇒ 现在按「表不存在」这一种错误精确处理，其余错误原样上抛。
	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", cfg.AdminUser).Scan(&count)
	if err != nil {
		if !isNoSuchTable(err) {
			return fmt.Errorf("查询管理员账号失败: %w", err)
		}
		// users 表不存在 ⇒ 先创建基础表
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

	// ★ 口令哈希 ★
	// ★ 绝不能退化成弱哈希 —— 取不到随机数时**必须报错**，不能写一个空/固定值 ★
	passwordHash, err := HashPassword(cfg.AdminPass)
	if err != nil {
		return fmt.Errorf("生成管理员口令哈希失败: %w", err)
	}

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

// isNoSuchTable 判定错误是否为「表不存在」。
//
// ★ 口径：只认 sqlite 的 "no such table" ★
// ★ 其余错误（锁超时 / 磁盘 IO / 损坏）一律上抛 ⇒ 不再被误当成「表不存在」★
func isNoSuchTable(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "no such table")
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
		"app.version": AppVersion,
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

// AppVersion 是写入种子数据的版本号。
//
// ★ 为什么单列一个常量 ★
// ★ 原实现把版本号**硬编码在种子数据里**（"v2.6.20"）⇒ 仓库版本前进了、
// ★ 数据库里的 app.version 还停在旧值 ⇒ 管理台显示的版本与真实版本不一致。
// ★ 现在由构建方（main.go）在编译期注入，缺省值仍保留一个可读串。
var AppVersion = "v2.6.20"

// HashPassword 生成口令哈希（PBKDF2-HMAC-SHA256）。
//
// ★ 为什么不能是「HASH(%s)」那种占位实现 ★
//
//	占位实现把**明文口令**原样写进 users.password_hash
//	⇒ 数据库文件即等于口令明文
//	⇒ 而这个 users 表装的是**管理员账号** ⇒ 一旦落盘就是全量凭据泄漏面。
//
// ★ 存储格式：pbkdf2-sha256$<iterations>$<salt-hex>$<dk-hex> ★
// ★ 盐来自 crypto/rand，★ 每次都不同 ⇒ 相同口令不会产生相同哈希行 ★
func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("口令不能为空")
	}
	salt := make([]byte, pbkdf2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		// ★ 取不到随机数 ⇒ 绝不能退化成固定盐/固定哈希 ⇒ 直接报错
		return "", fmt.Errorf("生成随机盐失败: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, pbkdf2KeyLen)
	if err != nil {
		return "", fmt.Errorf("派生口令密钥失败: %w", err)
	}
	return fmt.Sprintf("%s$%d$%s$%s",
		pbkdf2Prefix, pbkdf2Iterations,
		hex.EncodeToString(salt), hex.EncodeToString(dk)), nil
}

// VerifyPassword 校验口令是否匹配已存哈希。
//
// ★ 用常数时间比较（subtle.ConstantTimeCompare）★
// ⇒ 避免按字节提前返回 ⇒ 不给逐字节爆破留时间差。
func VerifyPassword(password, stored string) error {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != pbkdf2Prefix {
		return errors.New("口令哈希格式不支持")
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters <= 0 {
		return errors.New("口令哈希迭代次数非法")
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil {
		return errors.New("口令哈希盐值非法")
	}
	want, err := hex.DecodeString(parts[3])
	if err != nil {
		return errors.New("口令哈希值非法")
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iters, len(want))
	if err != nil {
		return fmt.Errorf("派生口令密钥失败: %w", err)
	}
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return errors.New("口令不匹配")
	}
	return nil
}

// Verify 验证数据库状态
func Verify(dbPath string) error {
	db, err := sql.Open(sqliteDriver, dbPath)
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer db.Close()

	// 检查关键表
	tables := []string{"schema_migrations", "users", "system_config"}
	for _, table := range tables {
		var count int
		// ★ 表名是**本文件内的硬编码常量**、不是外部输入 ⇒ 无注入面 ★
		err := db.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s", table)).Scan(&count)
		if err != nil {
			return fmt.Errorf("表 %s 不存在或查询失败: %w", table, err)
		}
	}

	return nil
}

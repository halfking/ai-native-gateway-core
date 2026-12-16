package db

// migrations_mode.go ——启动期 DDL 的执行模式（2026-12-16 P1-5）。
//
// ★ 这条改造解决的是**多副本形态**下的一个具体正确性问题：
//
//	`db.Open` 内部会跑 `ApplyMigrations`（一条很长的 ensure 链）⇒ 而
//	ensure 链里有大量「ALTER TABLE … ADD COLUMN IF NOT EXISTS」⇒
//	**即使列已存在也要取 ACCESS EXCLUSIVE 锁**才能逐列 no-op
//	（db.go 的 columnsAllPresent 注释自述这一点）。
//
//	⇒ 多副本**同时**启动时：N 个进程在同一批热表上排队抢 ACCESS EXCLUSIVE
//	  ⇒ 锁等待被放大 ⇒ 共享库持续写流下可能撞角色级 statement_timeout
//	  ⇒ 57014 击杀 ⇒ boot 重试再撞同一堵墙 ⇒ **postgres disabled**
//	  ⇒ 副本起不来（这与 245 07:23/07:26/07:35 三连败是同一族根因）。
//
// ★ 因此多副本形态的正确做法是：
//
//	**只有一份实例跑 DDL**，其余实例**只校验、不改 schema**。
//	⇒ 本文件给出三种模式：
//
//	  auto（默认）⇒ 跑 DDL（单实例形态的既有行为，**不变**）
//	  off         ⇒ **不跑 DDL**，改为**只读 catalog 校验**；
//	                校验发现关键对象缺失 ⇒ **响亮失败**（而不是自己补）
//	  validate ⇒ 不跑 DDL，且**不做校验**（纯只读连接，最宽松）
//
// ★ 为什么 "off" 要**校验并失败**，而不是直接跳过：
//
//	若副节点的二进制比主节点**旧**（schema 里没有它要用的新列）⇒
//	跳过 DDL 后它会带着**过期的 schema**去服务 ⇒ 运行时才 42703，
//	而那个错误出现在**请求路径**上（难以归因）⇒ 反而更难查。
//	⇒ 所以：启动期就**响亮地**说「schema 版本不匹配，请先跑 migrate」。
//
// ★ 迁移怎么跑：仓内已有 `gateway migrate` 子命令（cmd/gateway/migrate.go）
//   ⇒ 部署序列里**先跑 migrate，再起副本**即可。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MigrationsMode 决定启动期 DDL 的行为。
type MigrationsMode string

const (
	// MigrationsModeAuto：跑 DDL（默认，单实例形态的既有行为）。
	MigrationsModeAuto MigrationsMode = "auto"
	// MigrationsModeOff：不跑 DDL，只做 catalog 校验（多副本副节点用）。
	MigrationsModeOff MigrationsMode = "off"
	// MigrationsModeValidate：不跑 DDL，也不校验（纯只读连接）。
	MigrationsModeValidate MigrationsMode = "validate"
)

// migrationsModeEnv 是控制该模式的环境变量名。
const migrationsModeEnv = "LLM_GATEWAY_DB_MIGRATIONS_MODE"

// MigrationsModeFromEnv 解析启动期 DDL 模式。
//
// ★ 容错语义（与本包其它 env 开关一致）：**坏值不阻断启动**，但必须留痕
//
//	⇒ 未知值 ⇒ 按 auto 处理 + Warn。
func MigrationsModeFromEnv() MigrationsMode {
	raw := strings.TrimSpace(os.Getenv(migrationsModeEnv))
	switch strings.ToLower(raw) {
	case "", string(MigrationsModeAuto):
		return MigrationsModeAuto
	case string(MigrationsModeOff):
		return MigrationsModeOff
	case string(MigrationsModeValidate):
		return MigrationsModeValidate
	default:
		slog.Warn("unknown LLM_GATEWAY_DB_MIGRATIONS_MODE, falling back to auto",
			"value", raw,
			"accepted", "auto, off, validate")
		return MigrationsModeAuto
	}
}

// migrationsModeExplicit 报告该模式是否由 env **显式**设定。
//
// ★ 为什么需要它：auto 是「跑 DDL」的既有默认 ⇒ 若 env 没显式设，
//
//	我们**不能**擅自改成 off ⇒ 否则一次误配就让某个实例不再做 schema
//	自愈（而它可能正是唯一在跑自愈的那个）。
func migrationsModeExplicit() bool {
	return strings.TrimSpace(os.Getenv(migrationsModeEnv)) != ""
}

// requiredSchemaObjects 是网关**运行时真正依赖**的关键 schema 对象。
//
// ★ 为什么只列这一小撮：校验面必须**窄而准**——
//
//	宽面（把所有 ensure 过的对象都列进来）⇒ 会把「某个可选特性没开」
//	  误判成 schema 不匹配 ⇒ 副本起不来（比不做校验更糟）。
//	窄面（只列「缺了就会立刻 42703/42P01」的对象）⇒ 能在启动期抓到
//	  「二进制比 schema 新/旧」这种真问题，又不会误伤。
//
// ★每一项都是**热路径**上的对象：会话族是聊天主链路的写入目标，
//
//	credentials 是凭据与路由的写入目标。
var requiredSchemaObjects = []struct {
	relation string
	why      string
}{
	{"sessions", "会话族父表（聊天主链路写入目标）"},
	{"session_turns", "会话轮次表（聊天主链路写入目标）"},
	{"credentials", "凭据表（路由与探测的写入目标）"},
	{"api_keys", "API Key 表（鉴权读取面）"},
}

// CheckSchemaCompatibility 只读校验关键 schema 对象是否在位。
//
// ★ **只读**：全程只做 catalog 查询（to_regclass），**不产生任何 DDL**。
//
// ★ 返回值：
//   - nil ⇒ 关键对象齐全（或 catalog 不可读且已按 fail-open 放行）
//   - 非 nil  ⇒ 关键对象缺失 ⇒ 调用方应当**响亮失败**
//
// ★ fail-open 的那一条：catalog 查询本身失败（权限不足／catalog 异常）⇒
// **不阻断启动** ⇒ 因为「查不到」不等于「对象不存在」⇒ 但必须留痕。
func CheckSchemaCompatibility(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return nil
	}
	var missing []string
	for _, obj := range requiredSchemaObjects {
		var exists bool
		err := pool.QueryRow(ctx,
			`SELECT to_regclass('public.`+obj.relation+`') IS NOT NULL`).Scan(&exists)
		if err != nil {
			// ★ catalog 读不到 ⇒ 不当作「不存在」（那会误杀启动）⇒ fail-open + 留痕。
			slog.Warn("schema compatibility check: catalog probe failed (continuing)",
				"relation", obj.relation, "error", err)
			return nil
		}
		if !exists {
			missing = append(missing, fmt.Sprintf("%s（%s）", obj.relation, obj.why))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return &SchemaCompatibilityError{Missing: missing}
}

// SchemaCompatibilityError 报告关键 schema 对象缺失。
//
// ★ 它是一个**独立类型**（不是普通 error）⇒ 上层可以据此给出
//
//	「这是 schema 不匹配，不是连不上」的可操作提示
//	（与 db.IsSchemaMismatchError 的既有语义对齐）。
type SchemaCompatibilityError struct {
	Missing []string
}

func (e *SchemaCompatibilityError) Error() string {
	return "schema compatibility check failed: missing required relations: " +
		strings.Join(e.Missing, ", ")
}

// IsSchemaCompatibilityError 报告 err 是否是 schema 兼容性错误。
func IsSchemaCompatibilityError(err error) bool {
	var e *SchemaCompatibilityError
	return errors.As(err, &e)
}

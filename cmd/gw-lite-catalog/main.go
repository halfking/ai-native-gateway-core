// Command gw-lite-catalog 是 lite 形态的 SQLite 目录管理 CLI：
// 离线操作网关的同一 SQLite 库（网关进程外运行），提供：
//
//	gw-lite-catalog -db <path> provider-add -id kaixuan -base-url https://... -protocol openai \
//	    -models glm-5.3,minimax-m3 [-catalog-code kaixuan] [-api-key-env LLM_GATEWAY_LITE_KAIXUAN_KEY] \
//	    [-api-key-file <path>] [-credential-key <32B-base64>] [-secret-key <derived>]
//	gw-lite-catalog -db <path> provider-list
//	gw-lite-catalog -db <path> seed              # 首启引导：default 租户 + admin 用户（幂等）
//	gw-lite-catalog -db <path> admin-password   # 密码经 stdin 或 env 注入（不进 argv）
//
// 密钥纪律（与部署面同链）：
//   - API key 不接受命令行参数（argv 会进 shell history/进程列表）；
//     经 -api-key-env 指定的环境变量名 或 -api-key-file 文件注入，
//     Fernet 加密后落 credentials.encrypted_key；
//   - Fernet 钥匙：-credential-key 显式 32B-base64，或由 -secret-key 派生
//     （sha256 URL-safe base64，与网关 FernetKeyFromSecret 语义一致——
//     CLI 所用钥匙必须与网关进程的一致，否则解密失败 ⇒ 候选 fail-closed
//     不可路由；两者都不给 ⇒ 凭据可落库但网关无法解密，拒绝执行）；
//   - admin 密码：stdin 整行读入或 LLM_GATEWAY_LITE_ADMIN_PASSWORD env，
//     bcrypt 哈希入库（复用 pkg/authplugin/sqliteauth.SetAdminPassword）。
//
// 幂等性：provider-add 按 providers.id UPSERT；凭据（credentials.id =
// provider id）与绑定补缺失项、不动既有行。
package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin/sqliteauth"
	"github.com/kaixuan/llm-gateway-go/secret"
	sqlitestore "github.com/kaixuan/llm-gateway-go/storage/sqlite"
)

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gw-lite-catalog: "+format+"\n", args...)
	os.Exit(1)
}

func main() {
	dbPath := flag.String("db", "", "SQLite 数据库路径（网关 lite 形态的同一个库文件，必须）")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "用法: gw-lite-catalog -db <path> <command> [flags]\n\nCommands:\n")
		fmt.Fprintf(os.Stderr, "  provider-add    添加/更新供应商 + 凭据 + 模型绑定\n")
		fmt.Fprintf(os.Stderr, "  provider-list   列出供应商/凭据/绑定\n")
		fmt.Fprintf(os.Stderr, "  seed            首启引导：default 租户 + admin 用户（幂等，admin 已存在则不动）\n")
		fmt.Fprintf(os.Stderr, "  admin-password  设置 admin 用户密码（stdin 或 LLM_GATEWAY_LITE_ADMIN_PASSWORD env）\n")
		fmt.Fprintf(os.Stderr, "\nCommon flags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *dbPath == "" {
		flag.Usage()
		os.Exit(1)
	}
	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(1)
	}

	db, err := sqlitestore.OpenSQLite(*dbPath)
	if err != nil {
		fatal("open db: %v", err)
	}
	defer db.Close()

	// ★ 2026-12-05（12h 修订审计轮 · P1-2）：admin-password 是【交互式】子命令
	//   （可能从 stdin 等人输密码）⇒ 不能共用一个从入口就起算的 30s 超时 ctx
	//   ⇒ 否则「人想了 30 秒」⇒ ctx 早已过期 ⇒ SetAdminPassword 必然
	//   context deadline exceeded ⇒ 报错与真因（等太久）对不上、且密码没改成。
	// ⇒ 交互式子命令在【读完输入之后】再建自己的 ctx（见 adminPassword）。
	switch args[0] {
	case "provider-add":
		extra := args[1:]
		runWithTimeout(func(ctx context.Context) { providerAdd(ctx, db, extra) })
	case "provider-list":
		runWithTimeout(func(ctx context.Context) { providerList(ctx, db) })
	case "seed":
		runWithTimeout(func(ctx context.Context) { seedCmd(ctx, db) })
	case "admin-password":
		adminPassword(db)
	default:
		fatal("unknown command %q", args[0])
	}
}

// runWithTimeout 给非交互式子命令一个 30s 预算的 ctx。
func runWithTimeout(fn func(context.Context)) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fn(ctx)
}

// resolveCredentialKey 解析 Fernet 钥匙：显式 -credential-key（32B base64）
// 或 -secret-key 派生；两者都空 ⇒ fatal（避免落库后网关必然解不开）。
func resolveCredentialKey(credentialKey, secretKey string) []byte {
	raw, err := secret.FernetKeyFromSecret(secretKey, credentialKey)
	if err != nil {
		fatal("credential key: %v（-credential-key 显式 32B base64，或 -secret-key 派生；必须与网关进程一致）", err)
	}
	return raw
}

// readAPIKey 从 -api-key-env 环境变量或 -api-key-file 读取 API key 明文
// （两者互斥；都不给 ⇒ 返回空 = 落库不带密钥，网关侧该凭据 fail-closed）。
func readAPIKey(envName, filePath string) string {
	switch {
	case envName != "" && filePath != "":
		fatal("-api-key-env 与 -api-key-file 互斥")
	case envName != "":
		v := strings.TrimSpace(os.Getenv(envName))
		if v == "" {
			fatal("env %s 未设置或为空", envName)
		}
		return v
	case filePath != "":
		b, err := os.ReadFile(filePath)
		if err != nil {
			fatal("read api key file: %v", err)
		}
		v := strings.TrimSpace(string(b))
		if v == "" {
			fatal("api key file is empty: %s", filePath)
		}
		return v
	}
	return ""
}

func providerAdd(ctx context.Context, db *sql.DB, args []string) {
	fs := flag.NewFlagSet("provider-add", flag.ExitOnError)
	id := fs.String("id", "", "供应商 id（如 kaixuan，必须）")
	baseURL := fs.String("base-url", "", "上游 base URL（如 https://llm.kxpms.cn/v1，必须）")
	protocol := fs.String("protocol", "openai", "协议（openai / anthropic）")
	models := fs.String("models", "", "逗号分隔模型名（必须，如 glm-5.3,minimax-m3）")
	catalogCode := fs.String("catalog-code", "", "catalog_code（协议分派用；缺省 = id）")
	tenantID := fs.String("tenant", "default", "凭据归属租户")
	priority := fs.Int("priority", 50, "凭据优先级（小者先）")
	apiKeyEnv := fs.String("api-key-env", "", "API key 所在环境变量名（不进 argv）")
	apiKeyFile := fs.String("api-key-file", "", "API key 文件路径")
	credentialKey := fs.String("credential-key", "", "Fernet 钥匙（32B base64）")
	secretKey := fs.String("secret-key", "", "Fernet 钥匙派生源（sha256，与网关 -secret-key 同值）")
	if err := fs.Parse(args); err != nil {
		fatal("flags: %v", err)
	}
	if *id == "" || *baseURL == "" || *models == "" {
		fatal("provider-add 需要 -id / -base-url / -models")
	}
	if *credentialKey == "" && *secretKey == "" {
		fatal("必须提供 -credential-key 或 -secret-key（与网关进程同值，否则解密 fail-closed）")
	}
	fernet := resolveCredentialKey(*credentialKey, *secretKey)
	plaintextKey := readAPIKey(*apiKeyEnv, *apiKeyFile)

	code := *catalogCode
	if code == "" {
		code = *id
	}
	metaJSON, _ := json.Marshal(map[string]string{"catalog_code": code})
	now := time.Now().Unix()

	// providers UPSERT（base_url/protocol/metadata 更新；disabled 不动）。
	if _, err := db.ExecContext(ctx, `
		INSERT INTO providers (id, name, base_url, protocol, disabled, metadata_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, 0, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET base_url = excluded.base_url,
			protocol = excluded.protocol, metadata_json = excluded.metadata_json,
			updated_at = excluded.updated_at
	`, *id, *id, *baseURL, *protocol, string(metaJSON), now, now); err != nil {
		fatal("upsert provider: %v", err)
	}

	// credentials：同 id 幂等（credentials.id = provider id 单凭据模型）。
	enc := []byte(nil)
	if plaintextKey != "" {
		tok, err := secret.EncryptFernet([]byte(plaintextKey), fernet)
		if err != nil {
			fatal("encrypt api key: %v", err)
		}
		enc = tok
	}
	if plaintextKey != "" {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO credentials (id, tenant_id, provider_id, encrypted_key, priority, status, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'active', ?, ?)
			ON CONFLICT(id) DO UPDATE SET encrypted_key = excluded.encrypted_key,
				priority = excluded.priority, status = 'active', updated_at = excluded.updated_at
		`, *id, *tenantID, *id, enc, *priority, now, now); err != nil {
			fatal("upsert credential: %v", err)
		}
	} else {
		// 无 key：只补缺失的凭据行（已有凭据不动，避免清掉既有密文）。
		var exists int
		if err := db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM credentials WHERE id = ?`, *id).Scan(&exists); err != nil {
			fatal("probe credential: %v", err)
		}
		if exists == 0 {
			if _, err := db.ExecContext(ctx, `
				INSERT INTO credentials (id, tenant_id, provider_id, encrypted_key, priority, status, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, 'active', ?, ?)
			`, *id, *tenantID, *id, []byte{}, *priority, now, now); err != nil {
				fatal("insert credential: %v", err)
			}
		}
	}

	// models + bindings：逐个补缺失（models.canonical_name UNIQUE ⇒ 按
	// canonical_name 找已有行；bindings 复合主键 OR IGNORE）。
	names := strings.Split(*models, ",")
	bound := 0
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		var modelID string
		err := db.QueryRowContext(ctx,
			`SELECT id FROM models WHERE canonical_name = ?`, name).Scan(&modelID)
		if err != nil {
			if err == sql.ErrNoRows {
				res, errIns := db.ExecContext(ctx, `
					INSERT INTO models (id, canonical_name, modality, context_window, created_at, updated_at)
					VALUES (?, ?, 'text', 0, ?, ?)
				`, "m-"+name, name, now, now)
				if errIns != nil {
					fatal("insert model %s: %v", name, errIns)
				}
				modelID = "m-" + name
				_ = res
			} else {
				fatal("probe model %s: %v", name, err)
			}
		}
		if _, err := db.ExecContext(ctx, `
			INSERT OR IGNORE INTO credential_model_bindings (credential_id, model_id, available, created_at)
			VALUES (?, ?, 1, ?)
		`, *id, modelID, now); err != nil {
			fatal("bind %s: %v", name, err)
		}
		bound++
	}

	keyState := "without api key (candidates will fail closed)"
	if plaintextKey != "" {
		keyState = "api key encrypted and stored"
	}
	fmt.Printf("provider %q upserted: base_url=%s protocol=%s catalog_code=%s models=%d %s\n",
		*id, *baseURL, *protocol, code, bound, keyState)
}

func providerList(ctx context.Context, db *sql.DB) {
	rows, err := db.QueryContext(ctx, `
		SELECT p.id, p.base_url, COALESCE(p.protocol,''), p.disabled,
		       COALESCE(json_extract(p.metadata_json,'$.catalog_code'),''),
		       (SELECT COUNT(*) FROM credentials c WHERE c.provider_id = p.id),
		       (SELECT COUNT(*) FROM credential_model_bindings b
		         JOIN credentials c2 ON c2.id = b.credential_id
		        WHERE c2.provider_id = p.id),
		       (SELECT COUNT(*) FROM credential_model_bindings b
		         JOIN credentials c2 ON c2.id = b.credential_id
		         JOIN models m ON m.id = b.model_id
		        WHERE c2.provider_id = p.id AND m.canonical_name IS NOT NULL)
		FROM providers p ORDER BY p.id
	`)
	if err != nil {
		fatal("query providers: %v", err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id, baseURL, protocol, catalogCode string
		var disabled, creds, bindings, models int
		if err := rows.Scan(&id, &baseURL, &protocol, &disabled, &catalogCode, &creds, &bindings, &models); err != nil {
			fatal("scan: %v", err)
		}
		state := "enabled"
		if disabled != 0 {
			state = "disabled"
		}
		fmt.Printf("%s\t%s\t%s\t%s\tcredentials=%d bindings=%d named_models=%d\n",
			id, baseURL, protocol+"/"+catalogCode, state, creds, bindings, models)
		n++
	}
	if err := rows.Err(); err != nil {
		fatal("rows: %v", err)
	}
	if n == 0 {
		fmt.Println("(no providers — catalog empty; candidates will fail closed)")
	}
}

// seedCmd 首启引导：default 租户 + admin/super_admin（must_change_password=1）。
// 幂等：admin 已存在则原样返回（不重置密码）。初始密码取
// LLM_GATEWAY_LITE_ADMIN_PASSWORD env（非空时静默，不回显）；缺省时由
// SeedBootstrap 随机生成并经本命令 stdout 打印一次（库中只存 bcrypt 哈希）。
func seedCmd(ctx context.Context, db *sql.DB) {
	res, err := sqliteauth.SeedBootstrap(ctx, db, os.Getenv("LLM_GATEWAY_LITE_ADMIN_PASSWORD"))
	if err != nil {
		fatal("%v", err)
	}
	switch {
	case res.AdminCreated:
		fmt.Printf("seeded: tenant_created=%v admin_created=true\n", res.TenantCreated)
		if res.InitialPassword != "" {
			// 一次性输出：随机生成的初始密码。env 注入时该值为空、保持静默。
			fmt.Printf("initial admin password (change on first login): %s\n", res.InitialPassword)
		}
	default:
		fmt.Printf("seed: no-op (tenant_created=%v admin_exists=true)\n", res.TenantCreated)
	}
}

// adminPassword 设置 admin 密码：LLM_GATEWAY_LITE_ADMIN_PASSWORD env 优先，
// 否则从 stdin 读一行（不回显由调用终端决定；值不进 argv）。
//
// ★ 2026-12-05（12h 修订审计轮 · P1-2）：ctx 在【读完 stdin 之后】才建
//
//	⇒ 此前它是从 main() 入口就起算的 30s 超时 ⇒ 「人等密码想了 30 秒」
//	⇒ ctx 早已过期 ⇒ SetAdminPassword 必然 context deadline exceeded
//	⇒ 密码没改成、且报错与真因（等太久）对不上。
func adminPassword(db *sql.DB) {
	password := strings.TrimSpace(os.Getenv("LLM_GATEWAY_LITE_ADMIN_PASSWORD"))
	if password == "" {
		fmt.Fprint(os.Stderr, "输入新 admin 密码（回车结束）: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			fatal("read password from stdin: %v", err)
		}
		password = strings.TrimSpace(line)
	}
	if password == "" {
		fatal("password is empty")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := sqliteauth.SetAdminPassword(ctx, db, password); err != nil {
		fatal("%v", err)
	}
	fmt.Println("admin password updated (must_change_password cleared; bcrypt hash stored)")
}

// base64 编码辅助保留（供 -credential-key 校验提示用；编译期消费）。
var _ = base64.StdEncoding.EncodeToString

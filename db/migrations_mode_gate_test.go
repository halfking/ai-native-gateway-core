package db

// migrations_mode_gate_test.go —— 启动期 DDL 模式的门（2026-12-16 P1-5）。
//
// ★ 这道门钉的是**多副本形态**下的一个具体正确性问题：
//
//	`db.Open`内部跑 `ApplyMigrations`（长 ensure 链）⇒ 链里有大量
//	「ALTER TABLE … ADD COLUMN IF NOT EXISTS」⇒ **列已存在也要取
//	ACCESS EXCLUSIVE 锁**才能逐列 no-op ⇒ N 个副本**同时**启动时会在
//	同一批热表上排队 ⇒ 锁等待放大 ⇒ 可能撞角色级 statement_timeout
//	⇒ boot 重试再撞 ⇒ postgres disabled ⇒ **副本起不来**。
//
//	⇒ 正确形态：**只有一份实例跑 DDL**，其余**只校验、不改 schema**。
//
// ★ 门的三条腿：
//   ① 模式解析：auto 默认、off/validate 生效、坏值**不阻断**（回落 auto）；
//   ② 校验面必须**窄而准**（只查热路径上的关键对象）且**只读**
//      （★ 校验面若变成「把所有 ensure 对象都查一遍」⇒ 会把「某可选特性
//      没开」误判成不匹配 ⇒ 副本起不来，比不做校验更糟）；
//   ③ 接线门：`db.Open` 必须真的按模式分支（★ 只测解析函数不算数）。

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ── 腿 1：模式解析 ───────────────────────────────────────────────────

func TestMigrationsModeFromEnv(t *testing.T) {
	cases := []struct {
		raw  string
		want MigrationsMode
	}{
		{"", MigrationsModeAuto},
		{"auto", MigrationsModeAuto},
		{"AUTO", MigrationsModeAuto},
		{"off", MigrationsModeOff},
		{"OFF", MigrationsModeOff},
		{"validate", MigrationsModeValidate},
	}
	for _, c := range cases {
		t.Setenv(migrationsModeEnv, c.raw)
		if got := MigrationsModeFromEnv(); got != c.want {
			t.Errorf("mode(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestMigrationsMode_UnknownValueFallsBackToAuto(t *testing.T) {
	// ★ 坏值**不阻断启动**（与本包其它 env 开关一致）⇒ 回落 auto。
	t.Setenv(migrationsModeEnv, "nonsense")
	if got := MigrationsModeFromEnv(); got != MigrationsModeAuto {
		t.Fatalf("★ 未知模式必须回落 auto（★ 不阻断启动），★ 实际 %q", got)
	}
}

func TestMigrationsModeExplicit(t *testing.T) {
	t.Setenv(migrationsModeEnv, "")
	if migrationsModeExplicit() {
		t.Error("未设 env 时不应算显式设定")
	}
	t.Setenv(migrationsModeEnv, "off")
	if !migrationsModeExplicit() {
		t.Error("设了 env 时必须算显式设定")
	}
}

// ── 腿 2：校验面必须窄而准 ───────────────────────────────────────────

func TestRequiredSchemaObjectsAreNarrowAndHotPath(t *testing.T) {
	// ★ 校验面必须**窄**：每多一个对象，就多一个「误杀副节点启动」的机会。
	//   ⇒ 上限钉死 ⇒ 将来有人加对象时会被这条门拦下，必须同时给出理由。
	const maxObjects = 8
	if len(requiredSchemaObjects) > maxObjects {
		t.Fatalf("★ 校验面过宽（%d 个对象，★ 上限 %d）⇒ 误杀副节点启动的风险上升",
			len(requiredSchemaObjects), maxObjects)
	}
	// ★ 每一项都必须写清「为什么缺了会出事」⇒ 否则是随手加的。
	for _, obj := range requiredSchemaObjects {
		if strings.TrimSpace(obj.why) == "" {
			t.Errorf("★ requiredSchemaObjects 里的 %q 没有写明 why", obj.relation)
		}
		if !strings.HasPrefix(obj.relation, "public.") && strings.Contains(obj.relation, ".") {
			t.Errorf("★ relation %q 不应带 schema 前缀（查询里已固定 public.）", obj.relation)
		}
	}
	// ★ 热路径对象必须**在**清单里（会话族与凭据是聊天主链路的写入目标）。
	want := map[string]bool{"sessions": false, "session_turns": false, "credentials": false}
	for _, obj := range requiredSchemaObjects {
		if _, ok := want[obj.relation]; ok {
			want[obj.relation] = true
		}
	}
	for rel, present := range want {
		if !present {
			t.Errorf("★ 热路径对象 %q 必须在校验清单里", rel)
		}
	}
}

// ── 腿 3：校验失败必须能被识别为「schema 不兼容」而非「连不上」───────
func TestSchemaCompatibilityErrorIsDistinguishable(t *testing.T) {
	err := &SchemaCompatibilityError{Missing: []string{"sessions（会话族父表）"}}
	if !IsSchemaCompatibilityError(err) {
		t.Fatal("★ SchemaCompatibilityError 必须能被 IsSchemaCompatibilityError 识别")
	}
	if IsSchemaCompatibilityError(context.Canceled) {
		t.Fatal("★ 普通错误不得被误判为 schema 不兼容")
	}
	// ★ 与既有 PG 错误码那一臂**互不重叠**（处置不同：一个是权限/版本问题，
	//   一个是 catalog 错误码）。
	if IsSchemaMismatchError(err) {
		t.Error("★ SchemaCompatibilityError 不得被 IsSchemaMismatchError 吞掉（两者处置不同）")
	}
}

// ── 腿 4（接线门）：db.Open 必须真的按模式分支 ───────────────────────
//
// ★ 只测解析函数不够：若有人把 db.Open 里的分支删掉（恢复成恒跑 DDL），
//
//	腿 1～3 仍全绿，而多副本行为一点没变。
func TestDBOpenHonoursMigrationsMode(t *testing.T) {
	src := readMigrationsModeDBGo(t)
	openBody := migrationsModeFuncOf(src, "func Open(ctx context.Context, databaseURL string) (*DB, error) {")
	if !strings.Contains(openBody, "MigrationsModeFromEnv()") {
		t.Error("db.Open 内没有读 MigrationsModeFromEnv —— 启动期 DDL 模式没有接线")
	}
	if !strings.Contains(openBody, "MigrationsModeOff") {
		t.Error("db.Open 内没有 MigrationsModeOff 分支 —— 副节点仍会跑 DDL")
	}
	if !strings.Contains(openBody, "CheckSchemaCompatibility(") {
		t.Error("db.Open 内没有调用 CheckSchemaCompatibility —— 副节点跳过 DDL 后不校验 schema")
	}
	// ★ 仍必须保留 ApplyMigrations（auto 路径）。
	if !strings.Contains(openBody, "db.ApplyMigrations(ctx)") {
		t.Error("db.Open 内没有 ApplyMigrations 调用 —— auto 模式的既有行为被改掉了")
	}

	// ★★ 死分支盲区（★ 与 P1-3 的门同款教训）：★★
	//
	//   字符串断言只查「在不在」⇒ 把条件改成恒假就能骗过它 ⇒
	//   ⇒ 必须额外断言：分支条件里没有恒假项，且 off 分支**真的**调了校验。
	if strings.Contains(openBody, "case MigrationsModeOff:") &&
		strings.Contains(openBody, "false &&") {
		t.Error("★ db.Open 的模式分支里含恒假项（false && …）—— " +
			"模式切换**根本没生效**，而字符串断言仍会绿")
	}
	// ★ off 分支必须真的调校验（不是只判断不做事）。
	offIdx := strings.Index(openBody, "case MigrationsModeOff:")
	if offIdx < 0 {
		t.Error("db.Open 内没有 MigrationsModeOff 分支")
	} else {
		rest := openBody[offIdx:]
		if next := strings.Index(rest, "case "); next > 0 {
			rest = rest[:next]
		}
		if !strings.Contains(rest, "CheckSchemaCompatibility(") {
			t.Error("★ MigrationsModeOff 分支内没有调用 CheckSchemaCompatibility —— " +
				"跳过 DDL 后不校验 schema（副节点会带着过期 schema 去服务）")
		}
	}
}

// ── 腿 5：副节点 env 派生必须带上 off 模式 ──────────────────────────

func TestSecondaryEnvDerivationSetsMigrationsModeOff(t *testing.T) {
	src, err := os.ReadFile("../scripts/deploy-seamless-docker.sh")
	if err != nil {
		t.Fatalf("read deploy-seamless-docker.sh: %v", err)
	}
	s := string(src)
	if !strings.Contains(s, "LLM_GATEWAY_DB_MIGRATIONS_MODE=off") {
		t.Error("副节点 env 派生里没有 LLM_GATEWAY_DB_MIGRATIONS_MODE=off —— " +
			"副节点启动时会与主节点同时跑 ApplyMigrations ⇒ 在热表上排队抢 ACCESS EXCLUSIVE 锁")
	}
	// ★ 派生循环必须把它当「覆盖键」跳过 ⇒ 否则照抄主槽的值会覆盖掉。
	//
	//   ★ 断言用「正则 + 分隔符感知」而不是**相邻字面量**：覆盖清单是
	//     `A|B|C) continue ;;` 这样一个 case 模式 ⇒ 往后加任何新键都会
	//     打断「相邻字面量」匹配 ⇒ 门会**假红**（这是本轮真踩到的：
	//     加了 REPLICA_COUNT 之后旧断言就红了）。
	//   ⇒ 改成：找覆盖清单所在的 case 行，断言该行**以 `|` 分隔的键集合**里
	//     含目标键 ⇒ 加新键不会打断它。
	if !overrideKeyListed(s, "LLM_GATEWAY_DB_MIGRATIONS_MODE") {
		t.Error("覆盖键清单里没有 LLM_GATEWAY_DB_MIGRATIONS_MODE —— " +
			"照抄段会把主槽的值写进副节点 env，覆盖掉显式派生")
	}
}

// ── 辅助：读源文件并截取函数体 ──────────────────────────────────────

func readMigrationsModeDBGo(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("db.go")
	if err != nil {
		t.Fatalf("read db.go: %v", err)
	}
	return string(b)
}

func migrationsModeFuncOf(src, prefix string) string {
	i := strings.Index(src, prefix)
	if i < 0 {
		return ""
	}
	rest := src[i:]
	if j := strings.Index(rest, "\nfunc "); j > 0 {
		return rest[:j]
	}
	return rest
}

// ── 编译期断言：pgxpool 必须是本文件用到的类型（防止签名漂移）────────
var _ = func(p *pgxpool.Pool) error { return CheckSchemaCompatibility(context.Background(), p) }

// overrideKeyListed 报告 shell 脚本的「覆盖键 case 清单」里是否列出了 key。
//
// ★ 形态：形如
//
//	case "$_key" in
//	  LLM_GATEWAY_RUNTIME_ROLE|LLM_GATEWAY_DB_MAX_CONNS|...) continue ;;
//	;;
//
// ⇒ 因此判定口径＝「找含 `) continue` 的那行 ⇒ 按 `|` 切分 ⇒ 看目标键在不在」。
//
//	⇒ 加新键不会打断判定（★ 不像相邻字面量匹配那样脆弱）。
func overrideKeyListed(scriptSrc, key string) bool {
	for _, line := range strings.Split(scriptSrc, "\n") {
		if !strings.Contains(line, ") continue") {
			continue
		}
		// 只取 `) continue` **之前**的那段（键清单），再按 `|` 切分。
		//   ★ 关键：不能直接切整行 —— 最后一个键后面粘着 `) continue ;;`
		//     ⇒ 直接切会得到「LLM_..._COUNT) continue ;;」这种永远比不上的串。
		keysPart := line[:strings.Index(line, ") continue")]
		for _, part := range strings.Split(keysPart, "|") {
			if strings.TrimSpace(part) == key {
				return true
			}
		}
	}
	return false
}

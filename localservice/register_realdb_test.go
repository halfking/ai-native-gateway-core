package localservice

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestRealDBLocalCatalogMatchesGoFingerprints —— 【真库腿】：DB 里的本地目录
// 条目与 Go 侧指纹表逐条对齐。
//
// ★ 为什么要真库跑：provider_catalog 是**运行时真源**（端口/协议/启动提示词
//
//	都在那儿）⇒ 门必须证明「Go 表没跟 DB 漂」，而不是证明「Go 表跟自己一致」。
//
// ★ 无 DSN 时 skip（★ skip ≠ 通过，见门注释约定）。
func TestRealDBLocalCatalogMatchesGoFingerprints(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set ⇒ ★ 本门是【真库】腿 ⇒ 无 DSN 只能 skip")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	cat, err := LoadCatalog(ctx, pool)
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	entries := cat.Entries()
	if len(entries) == 0 {
		t.Fatal("真库里没有 kind='local' 的目录条目 ⇒ 门失效（口径漂了？）")
	}
	// ★ 端口口径（★ 第 159 轮改 ★）：★ 一个 hosting_type 可以有**多档**
	//   （★ whisper.cpp：8081 ＋ 8082 ★）⇒ ★ Go 兜底端口必须是**其中一档**
	tiers := cat.Tiers()
	for _, rt := range KnownRuntimes() {
		ports, ok := tiers[rt.Kind]
		if !ok {
			t.Errorf("真库里没有 hosting_type=%q 的本地条目 ⇒ Go 指纹认出来的服务注册不进去", rt.Kind)
			continue
		}
		hit := false
		for _, p := range ports {
			if p == rt.DefaultPort {
				hit = true
			}
		}
		if !hit {
			t.Errorf("hosting_type=%q 的真库端口 = %v，Go 兜底表 = %d ⇒ 两份真源漂了",
				rt.Kind, ports, rt.DefaultPort)
		}
		entry, ok := cat.ByKind(rt.Kind)
		if !ok {
			t.Errorf("真库里没有 hosting_type=%q 的本地条目 ⇒ Go 指纹认出来的服务注册不进去", rt.Kind)
			continue
		}
		if entry.Code == "" || entry.Protocol == "" {
			t.Errorf("hosting_type=%q 的目录条目缺 code/protocol：%+v", rt.Kind, entry)
		}
	}
}

// TestRealDBRegisterIsIdempotentAndRollsBack —— 【真库腿】：注册器在真 schema 上
// 真能跑通，且**幂等**。
//
// ★★★ 关键安全设计：整个测试在**一个事务里**跑，结尾回滚 ⇒ 真库**不留痕**。
//
//	（这条很重要：注册器是写生产表的 ⇒ 若用真库门去改生产数据，测试本身就
//	成了「改生产的机器」⇒ 一旦测试崩在中间，供应商/凭据就留在半状态。）
func TestRealDBRegisterIsIdempotentAndRollsBack(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set ⇒ ★ 本门是【真库】腿 ⇒ 无 DSN 只能 skip")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	// ★ 回滚：真库不留痕（这是这道门敢在生产库上跑的前提）。
	defer func() { _ = tx.Rollback(context.Background()) }()

	cat, err := LoadCatalog(ctx, tx)
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	entry, ok := cat.ByKind(KindOllama)
	if !ok {
		t.Skip("真库里没有 hosting_type=ollama 的条目 ⇒ 本门不适用")
	}

	triggered := 0
	reg := &Registrar{
		DB:      tx,
		Catalog: cat,
		Trigger: func(ctx context.Context, providerID int) error {
			triggered++
			return nil
		},
	}
	svc := Service{
		Kind:    KindOllama,
		RootURL: "http://127.0.0.1:11434",
		BaseURL: "http://127.0.0.1:11434/v1",
		// ★ Host/Port 由扫描器填（★ base_url 渲染要靠它们 ★）
		Host: "127.0.0.1",
		Port: 11434,
	}
	res, err := reg.Register(ctx, svc)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if res.ProviderID <= 0 {
		t.Fatalf("ProviderID = %d，want > 0（真库上没插出供应商行）", res.ProviderID)
	}
	if res.CredentialID <= 0 {
		t.Fatalf("CredentialID = %d，want > 0（真库上没插出占位凭据）", res.CredentialID)
	}
	if triggered != 1 {
		t.Errorf("trigger 调用 %d 次，want 1", triggered)
	}

	// 幂等：第二遍**不应**新建，也不应改 base_url。
	res2, err := reg.Register(ctx, svc)
	if err != nil {
		t.Fatalf("Register(第二次): %v", err)
	}
	if res2.Created {
		t.Error("第二次注册又新建了一行 ⇒ 不幂等")
	}
	if res2.BaseURLChanged {
		t.Error("第二次注册又改了 base_url ⇒ 不幂等")
	}
	if res2.ProviderID != res.ProviderID {
		t.Errorf("第二次注册的 provider_id = %d，want %d（应是同一行）", res2.ProviderID, res.ProviderID)
	}
	if res2.CredentialID != res.CredentialID {
		t.Errorf("第二次注册的 credential_id = %d，want %d（应是同一行）", res2.CredentialID, res.CredentialID)
	}

	// 供应商 code 必须等于目录条目的 code（否则注册出来的供应商与目录对不上）。
	var code string
	if err := tx.QueryRow(ctx, `SELECT code FROM providers WHERE id = $1`, res.ProviderID).Scan(&code); err != nil {
		t.Fatalf("读回供应商 code: %v", err)
	}
	if code != entry.Code {
		t.Errorf("供应商 code = %q，want %q（目录条目的 code）", code, entry.Code)
	}
}

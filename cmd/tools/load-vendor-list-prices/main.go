// Command load-vendor-list-prices writes **厂商目录价** into a provider's
// model_offers, so that the gateway can compute per-request cost for a
// supplier that publishes no machine-readable price list of its own.
//
// # Why this tool exists
//
// 211 生产实测（2026-11-30 成本可见性轮，provider 36 = Vapeur AI）：
//
//   · 上游响应里**没有**任何费用字段（usage 里只有 token）；
//   · 上游**没有**价目接口（/api/pricing、/api/status、/dashboard/billing/*
//     全部 404/空）；
//   · ⇒ 该供应商的 model_offers 价格列**全为 NULL** ⇒ 候选取价 0 ⇒
//     AssignRequestCost 返回 nil（「算不出来」）⇒ 落库 cost_usd = 0
//     ⇒ ⇒ 一条**没计价**的供应商在成本报表里长成「这一周成本 $0.00」。
//
// # 价格来源（本工具唯一的口径）
//
// `market_price_reference`（仓内既有表）里的 **vendor_list_in_per_1m /
// vendor_list_out_per_1m**：这是**厂商目录价**（Anthropic 官方 $2/$10、
// 阿里云 ¥8/¥28 …），不是这家中转的实付价。
//
// ★ 所以它写进去的 pricing_source 一律带 'vendor_list_' 前缀 ⇒
//   事后可按标签**一键回退**（-revert）⇒ 且报表上能看出「这是目录价估算」。
//
// ★ 缓存价只对 **Anthropic 系**（canonical_name LIKE 'claude%'）填：
//   Anthropic 公布的缓存价是「读 0.1×输入、写 1.25×输入」。
//   其余厂商的缓存价口径各不相同（实测 GLM/DeepSeek 的缓存价不在本仓的
//   参考表里）⇒ **不猜**：宁可留空（按输入价计 ⇒ 偏高），也不要写一个
//   编出来的数。
//
// # 它不会做的事
//
//   · 不覆盖运营手工设的价（pricing_source='manual'）⇒ 手工价优先；
//   · 不给「参考表里没有目录价」的模型写价（宁可未计价，不要假价）；
//   · 不写生产库以外的任何地方；默认 **dry-run**，必须显式 -apply 才落库。
//
// # 用法
//
//	go run ./cmd/tools/load-vendor-list-prices -provider 36                 # dry-run（默认）
//	go run ./cmd/tools/load-vendor-list-prices -provider 36 -apply          # 落库
//	go run ./cmd/tools/load-vendor-list-prices -provider 36 -revert         # 按标签回退
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/config"
)

const (
	// defaultSourceLabel 是写进 pricing_source 的标签前缀。
	// 回退就是按这个标签把价格清回 NULL。
	defaultSourceLabel = "vendor_list_20261130"

	// anthropicCacheReadRatio / anthropicCacheWriteRatio 是 Anthropic 公布的
	// 缓存价口径（读 0.1×输入、写 1.25×输入）。只对 Anthropic 系模型使用。
	anthropicCacheReadRatio  = 0.1
	anthropicCacheWriteRatio = 1.25
)

type offerRow struct {
	OfferID       int64
	RawModel      string
	CanonicalName string
	CanonicalID   int64
	Vendor        string
	InPrice       *float64
	OutPrice      *float64
	VendorCurr    string
	FXRate        *float64
	PriceSource   *string
	CurPriceIn    *float64
	CurPriceOut   *float64
}

func main() {
	providerID := flag.Int64("provider", 0, "provider id whose offers get priced")
	apply := flag.Bool("apply", false, "write to the database (default: dry-run)")
	revert := flag.Bool("revert", false, "clear prices written under -source-label")
	sourceLabel := flag.String("source-label", defaultSourceLabel, "pricing_source label to write / revert")
	flag.Parse()

	if *providerID <= 0 {
		fmt.Fprintln(os.Stderr, "-provider is required")
		os.Exit(2)
	}

	ctx := context.Background()
	cfg := config.Load()
	if strings.TrimSpace(cfg.DatabaseURL) == "" {
		fmt.Fprintln(os.Stderr, "database URL is not configured")
		os.Exit(2)
	}
	// ★ 直接用 pgxpool，**不走 db.Open** ⇒ 不会触发 boot 的 ensure 链
	//   （db.Open 会跑一整套 schema ensure/backfill ⇒ 对生产库是一次
	//   不该由「改价工具」触发的写入面）。
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "db connect failed: %v\n", err)
		os.Exit(2)
	}
	defer pool.Close()
	if *revert {
		if err := revertPrices(ctx, pool, *providerID, *sourceLabel, *apply); err != nil {
			fmt.Fprintf(os.Stderr, "revert failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := loadPrices(ctx, pool, *providerID, *sourceLabel, *apply); err != nil {
		fmt.Fprintf(os.Stderr, "load failed: %v\n", err)
		os.Exit(1)
	}
}

// loadPrices 是主流程：读 offer 与参考价 → 换算 USD → 写（dry-run 时只打印）。
func loadPrices(ctx context.Context, pool *pgxpool.Pool, providerID int64, sourceLabel string, apply bool) error {
	rows, err := pool.Query(ctx, `
		SELECT mo.id, mo.raw_model_name, COALESCE(mc.canonical_name, mo.canonical_raw_name, ''),
		       mo.canonical_id,
		       COALESCE(mpr.vendor_vendor, ''),
		       mpr.vendor_list_in_per_1m::float8, mpr.vendor_list_out_per_1m::float8,
		       COALESCE(mpr.vendor_list_currency, ''), mpr.fx_rate::float8,
		       mo.pricing_source, mo.unit_price_in_per_1m::float8, mo.unit_price_out_per_1m::float8
		FROM model_offers mo
		JOIN credentials c ON c.id = mo.credential_id
		LEFT JOIN models_canonical mc ON mc.id = mo.canonical_id
		LEFT JOIN market_price_reference mpr
		       ON mpr.canonical_id = mo.canonical_id AND mpr.dimension = 'standard'
		WHERE c.provider_id = $1
		ORDER BY mo.id
	`, providerID)
	if err != nil {
		return fmt.Errorf("query offers: %w", err)
	}
	defer rows.Close()

	type plan struct {
		row          offerRow
		inUSD        float64
		outUSD       float64
		cacheRead    *float64
		cacheWrite   *float64
		skipReason   string
		skipExisting bool
	}

	var (
		planned   []plan
		skipped   int
		manual    int
		noPrice   int
		updated   int
	)

	for rows.Next() {
		var r offerRow
		if err := rows.Scan(&r.OfferID, &r.RawModel, &r.CanonicalName, &r.CanonicalID,
			&r.Vendor, &r.InPrice, &r.OutPrice, &r.VendorCurr, &r.FXRate,
			&r.PriceSource, &r.CurPriceIn, &r.CurPriceOut); err != nil {
			return fmt.Errorf("scan offer: %w", err)
		}

		// 运营手工价优先：工具不覆盖人的决定。
		if r.PriceSource != nil && strings.TrimSpace(*r.PriceSource) == "manual" {
			manual++
			skipped++
			continue
		}
		if r.InPrice == nil || r.OutPrice == nil || *r.InPrice <= 0 || *r.OutPrice <= 0 {
			noPrice++
			skipped++
			continue
		}

		inUSD, outUSD, err := toUSD(*r.InPrice, *r.OutPrice, r.VendorCurr, r.FXRate)
		if err != nil {
			noPrice++
			skipped++
			continue
		}

		p := plan{row: r, inUSD: inUSD, outUSD: outUSD}
		// 缓存价只对 Anthropic 系填（其它厂商口径未知 ⇒ 不猜）。
		if strings.HasPrefix(strings.ToLower(r.CanonicalName), "claude") {
			cr := inUSD * anthropicCacheReadRatio
			cw := inUSD * anthropicCacheWriteRatio
			p.cacheRead = &cr
			p.cacheWrite = &cw
		}
		planned = append(planned, p)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate offers: %w", err)
	}

	fmt.Printf("provider %d：offer 总数 %d（可计价 %d / 跳过 %d：手工价 %d、无目录价 %d）\n",
		providerID, len(planned)+skipped, len(planned), skipped, manual, noPrice)

	for _, p := range planned {
		fmt.Printf("  offer %d  %-28s in=%.6f out=%.6f USD  vendor=%s\n",
			p.row.OfferID, p.row.RawModel, p.inUSD, p.outUSD, p.row.Vendor)
	}

	if !apply {
		fmt.Printf("\n[dry-run] 未落库。加 -apply 才写（pricing_source=%s）。\n", sourceLabel)
		return nil
	}

	// ★ 2026-12-01 审计轮 P2-1 收口：apply 循环包进**单事务**。
	// 旧写法逐条 pool.Exec ⇒ 中途失败（网络断/约束冲突）留下「半价目表」：
	// 一部分 offer 是 vendor_list_ 新价、一部分还是旧值 ⇒ 计价口径不一致。
	// 单事务 ⇒ 要么全部生效、要么全部不生效；重跑幂等（dry-run 再确认后 -apply）。
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	// ★ committed 标志位模式：任何未提交路径（含 Exec/Commit 失败、ctx 取消）
	// 都回滚。不用「defer 看 err」的写法——循环内 tag, err := 会**遮蔽**外层
	// err ⇒ defer 读到的 err 恒为 nil ⇒ 失败路径不回滚（自检抓到的坑）。
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()
	for _, p := range planned {
		tag, err := tx.Exec(ctx, `
			UPDATE model_offers SET
				unit_price_in_per_1m = $2,
				unit_price_out_per_1m = $3,
				cache_read_price_per_1m = $4,
				cache_write_price_per_1m = $5,
				currency = 'USD',
				pricing_source = $6,
				pricing_updated_at = now()
			WHERE id = $1
		`, p.row.OfferID, p.inUSD, p.outUSD, p.cacheRead, p.cacheWrite, sourceLabel)
		if err != nil {
			return fmt.Errorf("update offer %d: %w", p.row.OfferID, err)
		}
		updated += int(tag.RowsAffected())
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	committed = true
	fmt.Printf("\n已写入 %d 条 offer（pricing_source=%s）。回退：-revert -source-label %s\n",
		updated, sourceLabel, sourceLabel)
	return nil
}

// revertPrices 按标签把价格清回 NULL（= 回到「未计价」语义）。
func revertPrices(ctx context.Context, pool *pgxpool.Pool, providerID int64, sourceLabel string, apply bool) error {
	q := `
		UPDATE model_offers mo SET
			unit_price_in_per_1m = NULL,
			unit_price_out_per_1m = NULL,
			cache_read_price_per_1m = NULL,
			cache_write_price_per_1m = NULL,
			pricing_source = NULL,
			pricing_updated_at = now()
		FROM credentials c
		WHERE c.id = mo.credential_id AND c.provider_id = $1 AND mo.pricing_source = $2
	`
	if !apply {
		var n int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM model_offers mo JOIN credentials c ON c.id = mo.credential_id
			WHERE c.provider_id = $1 AND mo.pricing_source = $2
		`, providerID, sourceLabel).Scan(&n); err != nil {
			return fmt.Errorf("count: %w", err)
		}
		fmt.Printf("[dry-run] provider %d 有 %d 条 offer 带标签 %s，将被清回未计价。加 -apply 才执行。\n",
			providerID, n, sourceLabel)
		return nil
	}
	tag, err := pool.Exec(ctx, q, providerID, sourceLabel)
	if err != nil {
		return fmt.Errorf("revert: %w", err)
	}
	fmt.Printf("已回退 %d 条 offer（pricing_source=%s）。\n", int(tag.RowsAffected()), sourceLabel)
	return nil
}

// toUSD 把目录价换算成 USD。
//
// ★ 不猜汇率：CNY 行必须带 fx_rate，否则**放弃**这一行（宁可未计价）。
// ★ USD 行直接用。
func toUSD(in, out float64, currency string, fx *float64) (float64, float64, error) {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "USD":
		return in, out, nil
	case "CNY":
		if fx == nil || *fx <= 0 {
			return 0, 0, fmt.Errorf("CNY price without fx_rate")
		}
		return in / *fx, out / *fx, nil
	default:
		return 0, 0, fmt.Errorf("unsupported currency %q", currency)
	}
}

var _ = time.Now

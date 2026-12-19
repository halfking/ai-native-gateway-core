package metrics

import (
	"strings"
	"testing"
)

// 这组用例钉住 accountActivityReadSQL 的**性能形态**（2026-12-19 慢查询根因修复轮）。
//
// # 背景：154 生产库实测的 500 根因
//
// `GET /api/admin/tenants/v2/{code}/stats` 与用户用量统计 V2 走同一条
// accountActivityReadSQL。原实现的 buckets 腿是：
//
//	FROM bounded
//	CROSS JOIN LATERAL (VALUES
//		('models', …), ('apps', …), ('keys', …)) d(kind,id,bucket_key,name)
//	GROUP BY d.kind, d.id, d.bucket_key
//
// ⇒ LATERAL (VALUES) 把**每行摊成 3 行**再聚合。生产实测
// （tenant=default / 7 天窗口 / bounded 528,123 行）：
//
//	Cross Join LATERAL → 1,584,285 行（3× 放大）→ HashAggregate 5.8s
//	整条 accountActivityReadSQL → 8.59s
//
// ⇒ 冷缓存下必然撞 usageAggregateTimeout(30s) ⇒ 端点 500。
//
// # 本轮修法：三条 UNION ALL 腿，各自 GROUP BY（不再摊行）
//
// 生产对拍（冻结窗口，排除两次查询之间的新写入）：
//
//	租户视角（$4=''）  old 5773B ≡ new 5773B（逐字节相同）
//	用户视角（$4<>''） old 4744B ≡ new 4744B（逐字节相同）
//
// # 这道门钉的是什么
//
//	① buckets 段**不得**再出现 CROSS JOIN LATERAL（VALUES …）——它就是 3× 放大的来源；
//	② 三条腿（models / apps / keys）必须都在，且各自的 GROUP BY 键与原
//	   LATERAL 的 bucket_key 表达式**逐字同源**（models⇒model、
//	   apps⇒coalesce(nullif(application_code,''), application_id::text, '__unknown__')、
//	   keys⇒api_key_id）；
//	③ keys 腿的可见性条件必须与原 WHERE `($4<>'' OR d.kind <> 'keys')` 等价
//	   ⇒ **用户视角（$4<>''）保留、租户视角（$4=''）排除**。
//	   ★ 这个方向搞反过一次：首版写成 `$4=''` ⇒ 租户视角凭空多出 top_keys
//	   （生产对拍：旧版 top_keys=[]、新版 13 条）⇒ 门禁在此钉住方向。
//
// # 为什么用静态判据而不是真库跑
//
//	真库形态在 internal/metricsstore/projection_integration_test.go 里已有
//	（那里会真跑 SQL 校验 payload 语义）；本门只钉「不回到 3× 放大形态」
//	与「三腿口径对齐」，故不依赖真库、可在 CI 无库环境跑。

// accountActivityBucketsSection 截出 accountActivityReadSQL 里 buckets 那段。
func accountActivityBucketsSection(t *testing.T) string {
	t.Helper()
	start := strings.Index(accountActivityReadSQL, "), buckets AS (")
	if start < 0 {
		t.Fatal("accountActivityReadSQL 里找不到 buckets CTE")
	}
	start += len("), buckets AS (")
	end := strings.Index(accountActivityReadSQL[start:], "), top_buckets AS (")
	if end < 0 {
		t.Fatal("accountActivityReadSQL 里找不到 top_buckets CTE")
	}
	return accountActivityReadSQL[start : start+end]
}

func TestAccountActivityBuckets_NoLateralRowAmplification(t *testing.T) {
	buckets := accountActivityBucketsSection(t)
	if strings.Contains(buckets, "CROSS JOIN LATERAL") {
		t.Error("buckets 段不得再用 CROSS JOIN LATERAL (VALUES …)：它把每行摊成 3 行，" +
			"生产实测 528,123 行 → 1,584,285 行，是该端点 500 的根因")
	}
	if strings.Contains(buckets, "JOIN LATERAL") {
		t.Error("buckets 段不得出现任何 JOIN LATERAL")
	}
	// 三条腿必须都存在（各自的 kind 字面量）。
	for _, kind := range []string{"'models'", "'apps'", "'keys'"} {
		if !strings.Contains(buckets, kind) {
			t.Errorf("buckets 段缺少 %s 腿", kind)
		}
	}
	// 三条腿用 UNION ALL 连接（不是 UNION：UNION 会去重、改变行集）。
	if n := strings.Count(buckets, "UNION ALL"); n != 2 {
		t.Errorf("buckets 段应有 2 个 UNION ALL 连接三条腿，实测 %d", n)
	}
}

func TestAccountActivityBuckets_LegGroupingKeysMatchOriginal(t *testing.T) {
	buckets := accountActivityBucketsSection(t)

	// models 腿：原 bucket_key=model ⇒ 按 model 分组。
	if !strings.Contains(buckets, "FROM bounded GROUP BY model") {
		t.Error("models 腿必须按 model 分组（与原 LATERAL 的 bucket_key 同源）")
	}
	// apps 腿：原 bucket_key=coalesce(nullif(application_code,''), application_id::text, '__unknown__')
	// ⇒ 必须按**同一个表达式**分组；用位置号 GROUP BY 2 会指向 id 列（实测报错）。
	appKey := "coalesce(nullif(application_code,''), application_id::text, '__unknown__')"
	if !strings.Contains(buckets, "GROUP BY "+appKey) {
		t.Errorf("apps 腿必须按 %s 分组", appKey)
	}
	if strings.Contains(buckets, "GROUP BY 2") {
		t.Error("apps 腿不得用位置号 GROUP BY 2（那会指向 id 列，实测 PG 报错）")
	}
	// keys 腿：原 bucket_key=api_key_id::text ⇒ 按 api_key_id 分组。
	if !strings.Contains(buckets, "GROUP BY api_key_id") {
		t.Error("keys 腿必须按 api_key_id 分组")
	}
}

func TestAccountActivityBuckets_KeysLegVisibilityMatchesOriginal(t *testing.T) {
	buckets := accountActivityBucketsSection(t)

	// 原 WHERE: `($4<>'' OR d.kind <> 'keys')`
	//   $4<>'' （用户视角）⇒ 条件恒真 ⇒ keys 保留
	//   $4=''  （租户视角）⇒ 只保留 kind<>'keys' ⇒ keys 排除
	// 等价改写：keys 腿 WHERE `api_key_id IS NOT NULL AND $4<>''`
	if !strings.Contains(buckets, "api_key_id IS NOT NULL AND $4<>''") {
		t.Error("keys 腿的可见性条件必须是 `api_key_id IS NOT NULL AND $4<>''`：" +
			"用户视角保留 keys、租户视角排除 keys（与原 WHERE `($4<>'' OR d.kind <> 'keys')` 等价）")
	}
	if strings.Contains(buckets, "api_key_id IS NOT NULL AND $4=''") {
		t.Error("keys 腿的可见性条件方向反了：`$4=''` 会让**租户**视角凭空多出 top_keys" +
			"（生产对拍实测：旧版 top_keys=[]、错误版本 13 条）")
	}
}

// TestAccountActivityReadSQL_NoAmplificationShape 复核整条 SQL 里没有第二处
// LATERAL 放大点（session dashboard 那两处 LATERAL 是**别的包**的 SQL，
// 语义不同，不在本门范围）。
func TestAccountActivityReadSQL_NoAmplificationShape(t *testing.T) {
	if strings.Contains(accountActivityReadSQL, "CROSS JOIN LATERAL") {
		t.Error("accountActivityReadSQL 不得再含 CROSS JOIN LATERAL")
	}
}

// TestAccountActivityBuckets_LegsMeasuresMatchConstant 钉住三腿 measures 与
// accountActivityMeasures 常量的一致性（2026-12-19 修订审计轮补）。
//
// 三腿是 accountActivityMeasures 的**硬编码展开**（UNION ALL 各腿无法引用
// 同一 CTE 列集，只能复制）。风险：未来常量增删列时三腿不会自动同步 ⇒
// buckets 与 kpi/daily 口径漂移。本门要求：常量的每个非空行在 buckets 段
// 恰好出现 **3 次**（三条腿各一次）——常量演化而腿未跟 ⇒ 红门。
func TestAccountActivityBuckets_LegsMeasuresMatchConstant(t *testing.T) {
	buckets := accountActivityBucketsSection(t)
	for _, line := range strings.Split(accountActivityMeasures, "\n") {
		measure := strings.TrimSpace(line)
		if measure == "" {
			continue
		}
		if n := strings.Count(buckets, measure); n != 3 {
			t.Errorf("measures 行 %q 在 buckets 三腿中出现了 %d 次（应为 3 次）："+
				"三腿 measures 是 accountActivityMeasures 的硬编码展开，"+
				"常量演化时必须三腿同步，否则 buckets 与 kpi/daily 口径漂移", measure, n)
		}
	}
}

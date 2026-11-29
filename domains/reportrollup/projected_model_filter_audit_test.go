package reportrollup

// projected_model_filter_audit_test.go —— V2 投影路径的模型过滤谓词回归门
// （2026-11-30 真库实测轮）。
//
// 审计发现：同一个模型筛选在两条读面上给出**不同的行集**——
//
//	· full report 侧：先把用户给的 canonical 名展开成 raw 名集合
//	  （expandModelFilter），谓词走 `raw_model_name=ANY($n)`
//	  ⇒ **丢掉了 outbound_model 臂**；
//	· 日维度分页侧：当时不展开，谓词走
//	  `(raw_model_name=$1 OR outbound_model=$1)` ⇒ 保留着该臂。
//
// 真库实测（PG17 空夹具库，2026-11-30）：夹具行 raw_model_name='page-model'
// 且 outbound_model='alias-model'，筛选 Model='alias-model' ⇒
// 全量导出 0 行、同一天的分页 1 行 ⇒ 导出与页面互相矛盾。
//
// 语义事实（决定了谓词形状，见 internal/metricsstore/projection.go）：
//
//	request_metrics.outbound_model = COALESCE(models_canonical.canonical_name,
//	                                        raw_model_name)
//	  ⇒ **canonical 名存在 outbound_model 这一列**；
//	request_metrics.raw_model_name  = usage_facts 的 raw 名。
//
// ⇒ 用户按 canonical 名筛选时，一行的 raw 名与 canonical 名可以不同
//   （canonical-test 的家族 raw 名是 raw-report）⇒ 这类行**只能**靠
//   outbound_model 臂命中 ⇒ 展开后必须保留该臂，否则 canonical 筛选恒空。
//
// 本门钉住三件事：
//  1. 展开后（Model 与 ModelNames 同时存在）两个臂都在，且共用同一个参数；
//  2. 调用方直接给 raw 名集合（只有 ModelNames）时保持 raw-only —— 已发布
//     单元格的 group_key 就是 raw_model_name，多一条臂就会让单元格与实时
//     查询给出不同的行集；
//  3. 未展开（只有 Model）时保持原有的两臂等值匹配（V2 旧行为不能变）。

import (
	"strings"
	"testing"
	"time"
)

func projectedFilterArgs() []any {
	return []any{time.Now(), time.Now().AddDate(0, 0, 1), "Asia/Shanghai", false}
}

func TestProjectedGrainWhere_ExpandedModelKeepsTheOutboundArm(t *testing.T) {
	where, args := projectedGrainWhere(
		GrainFilter{Model: "canonical-test", ModelNames: []string{"canonical-test", "raw-report"}},
		projectedFilterArgs())
	if !strings.Contains(where, "raw_model_name=ANY($5)") {
		t.Errorf("展开后的模型过滤没走 raw 名集合：\n%s", where)
	}
	if !strings.Contains(where, "outbound_model=ANY($5)") {
		t.Errorf("展开后的模型过滤丢了 outbound 臂（canonical 名会筛空）：\n%s", where)
	}
	if !strings.Contains(where, "OR outbound_model=ANY($5)") {
		t.Errorf("两个臂没并在一个条件里：\n%s", where)
	}
	// 集合只占一个参数（两臂共用它）。
	if len(args) != 5 {
		t.Errorf("参数个数 = %d，期望 5（集合占 1 个）", len(args))
	}
}

func TestProjectedGrainWhere_ExplicitModelNamesStayRawOnly(t *testing.T) {
	// 调用方直接给 raw 名集合 ⇒ 过滤语义就是 raw 名本身。
	where, _ := projectedGrainWhere(GrainFilter{ModelNames: []string{"page-model"}}, projectedFilterArgs())
	if !strings.Contains(where, "raw_model_name=ANY($5)") {
		t.Errorf("raw 名集合过滤没走 = ANY：\n%s", where)
	}
	if strings.Contains(where, "outbound_model") {
		t.Errorf("raw 名集合过滤多了一条 outbound 臂（与已发布单元格的行集不再一致）：\n%s", where)
	}
}

func TestProjectedGrainWhere_UnexpandedModelKeepsBothArms(t *testing.T) {
	where, args := projectedGrainWhere(GrainFilter{Model: "page-model"}, projectedFilterArgs())
	if !strings.Contains(where, "(raw_model_name=$5 OR outbound_model=$5)") {
		t.Errorf("未展开的模型过滤没保持两臂等值匹配：\n%s", where)
	}
	if len(args) != 5 {
		t.Errorf("参数个数 = %d，期望 5（单值占 1 个）", len(args))
	}
}

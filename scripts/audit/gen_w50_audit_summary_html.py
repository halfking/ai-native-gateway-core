#!/usr/bin/env python3
"""生成 W50 两周审计总结 HTML（图表 + 遗留项）。

用法：python3 -I scripts/audit/gen_w50_audit_summary_html.py <输出路径>
"""
import html
import sys
from pathlib import Path

OUT = Path(sys.argv[1] if len(sys.argv) > 1 else "docs/audit/weekly-audit-2026-W50.html")

FIXED = [
    ("F1", "P0", "留存登记册旧判据被新读数击穿",
     "legacy 回滚锚点被误归类为「静态对象」并钉绝对字节；252 侧实测已从 2,836,620 行/893,845,504 B 变为 6,065,757 行/1,903,460,352 B",
     "改为「行数精确钉(count(*) 口径) + 字节量级带(1 GiB, 2 GiB]」；新增负控 TestSection14343LegacyByteBandHasTeeth",
     "admin/section_14343_retention_shape_test.go"),
    ("F2", "P0", "docs 快照台账漏登记（origin/main 既有红）",
     "docs/audit/2026-12-13-审核目标增补-部署与整理轮.md 由版本号提交 ffaddeb2ea 引入，含 1 处 admin/subscription_plans.go:361 却未登记 ⇒ 违反判据 C3",
     "补登记 1 行；在 origin/main 纯树复现红 → 修复后转绿",
     "scripts/ursmcheck/docs_snapshot_ledger.tsv"),
    ("F3", "P1", "登记册证据列与实测读数脱节",
     "刷新后表头是 reading-date: 2026-12-14，16 行 evidence 仍写着 2026-10-22 的旧字节/旧比值/旧分区数",
     "逐行改写为 2026-12-14 实测值并注明来源日志与时间",
     "scripts/audit/retention_shape_findings.tsv"),
    ("F4", "P1", "两份 IA 文档重复且状态过期",
     "s14359-refresh-operation-checklist.md(409行) 与 s14359-risk-assessment.md(44行) 内容高度重叠，且都停留在「待批准/下轮实施」而刷新已实施",
     "合并为 s14359-retention-refresh-audit-record.md（按已实施现状重写）",
     "docs/ia-preview/"),
    ("F5", "P2", "行数口径混用精确值与估算值",
     "登记册 rows 口径为 count(*) 精确值(R2)，但 R8 的 n_live_tup 给出 6,071,871（估算，差 6,114 行）",
     "统一取 R2 精确值 6,065,757，并在测试注释写明两口径差异",
     "admin/section_14343_retention_shape_test.go"),
    ("F6", "P1", "API 文档按推测写，与实现 5 处不符",
     "创建返回实为 200+{id,message}(文档写 201+完整对象)；更新端点实为 PATCH(文档写 PUT)；列表实为裸数组(文档写包装对象)；/api/models 实为 {total,items}；过滤参数实为 status/family/modality(vendor/search/limit/offset 实现里不存在)",
     "按实现实测重写两份 API 文档",
     "docs/api/provider-management-api.md, docs/api/model-catalog-api.md"),
    ("F7", "P1", "恒绿测试：零断言的功能验证",
     "TestAPIEndpoints_FunctionalVerification 只有 t.Logf ⇒ 对任何实现回归都永远绿 ⇒ 等于没有门",
     "改为逐端点真调用 handler + 断言状态码与响应体是合法非空 JSON（9 子用例）",
     "admin/api_validation_test.go"),
    ("F8", "P2", "归档搬移后台账未重钉（origin/main 既有红）",
     "ff8f478529 改了 docs/audit/2026-12-07-Codex-web_search… 却未更新登记册 sha ⇒ TestDocsSnapshotLedgerIsFresh 红",
     "按既有协议（3b8f3d58a2）按当前路径重钉",
     "scripts/ursmcheck/docs_snapshot_ledger.tsv"),
]

CLEANUP = [
    ("分支", "feature/api-validation", "有价值 → 修正后合入 main，随后删除", "已删"),
    ("分支", "huangzhouzixuan/merganser", "与 feature/api-validation 同 SHA 的纯别名，无独有提交", "已删"),
    ("分支", "ia/s14359-refresh", "含 2 处缺陷 → 修正后合入 main", "已删"),
    ("分支", "huangzhouzixuan/cabezon / loach", "并行车道新建、干净、ahead=0（已并入 main）", "已删"),
    ("worktree", "llm-gateway-go-v1acct", "陈旧暂存区（要删的两份文档在 main 上都存在）→ 丢弃后移除", "已删"),
    ("worktree", "orca/…/merganser", "唯一内容已提交到 feature/api-validation 并合入 main", "已删"),
    ("worktree", "/private/tmp/gate-base", "detached @ main 祖先；未跟踪测试被 main 更强版本覆盖", "已删"),
    ("worktree", "/private/tmp/lgw-deploy-main", "detached @ main 祖先；仅版本戳差异（main 已是 3257）", "已删"),
    ("worktree", "/private/tmp/lgw-maincheck", "本轮自建的对拍树", "已删"),
    ("ref", "probe/audit/05-cursor-i18n-deadkeys", "8 个 routingAudit.ts 与 main 逐字相同 ⇒ 纯冗余", "已删"),
    ("ref", "probe/audit/06-cursor-inflight-snapshot2", "zh-TW/common.ts 仅 5 行且重复 dialog: 键（main 583 行 1 键）⇒ 损坏快照", "已删"),
    ("ref", "probe/audit/06-cursor-three-tier-quota-i18n", "15/16 文件与 main 不同 ⇒ 唯一副本，先保全为 tag 再清 ref",
     "已保全为 tag archive/probe-cursor-three-tier-quota-i18n-20261214"),
]

OPEN = [
    ("L1", "lifecycle.usage_facts_ttl_days 生产侧仍无登记（R7 实测 = 0）⇒ usage_facts 族无界增长",
     "需部署", "部署授权", "待拍板"),
    ("L2", "probe/audit/06-cursor-three-tier-quota-i18n 的 i18n 对齐未入 main",
     "probe 非正式 remote ⇒ fetch --prune 不清理；已保全为 tag", "属主决定合入与否", "已保全待决"),
    ("L3", "route_incident_events 留存 worker 零生产调用方（形态 B）",
     "属主决策；当前数据下接线无收益（R9 实测最早行 2026-11-17 ⇒ 超 30 天行 = 0）", "属主", "待拍板"),
    ("L4", "session_summaries 归档器从未归档 ⇒ trimmer 每轮删 0 行（形态 C）", "属主决策", "属主", "待拍板"),
    ("L5", "ursm_node_snapshot_min 迁移 830 为 manual-by-design ⇒ 新装库必重现 bloat", "属主未拍板", "属主", "待拍板"),
    ("L6", "登记册陈旧度上限 45 天 ⇒ 下次刷新死线 2026-12-28", "到期需再跑只读脚本", "轮次机制", "已排期"),
    ("L7", "docs/audit-master-index.md 仍标「最后更新 2026-12-04」且含死链 audit-patterns/data-consistency.md",
     "需编辑索引", "本车道", "登记未处置"),
    ("L8", "TestAdminSQLDoesNotReferenceUndeliveredSchema 在 admin 包仍红",
     "366_subscription_plans.sql 未投递族；豁免表已认领（到期 2027-01-10）", "并行车道", "既有红"),
]

GATES = [
    ("go build ./...", "0", "PASS", "否"),
    ("go vet ./admin/ ./scripts/ursmcheck/", "0", "PASS", "否"),
    ("gofmt -l（3 个改动 .go）", "0 行输出", "PASS", "否"),
    ("go test ./admin -run 'TestSection143(43|59)|TestProviderManagementAPI|TestModelCatalogAPI|TestAPIEndpoints'",
     "35 PASS（含子用例）", "PASS", "否"),
    ("go test ./scripts/ursmcheck -run 'TestDocsSnapshot|TestAgentsMd'", "ok 22.497s", "PASS",
     "F2/F8 修好了 main 上的红"),
    ("go test ./admin（全包）", "1 红：TestAdminSQLDoesNotReferenceUndeliveredSchema", "既有红（豁免认领）",
     "否（在 origin/main 纯树复现同样红）"),
]

ROWS_FIXED = "".join(
    f"<tr><td class='mono'>{html.escape(i)}</td><td><span class='tag {c.lower()}'>{c}</span></td>"
    f"<td><b>{html.escape(t)}</b></td><td>{html.escape(root)}</td><td>{html.escape(fix)}</td>"
    f"<td class='mono small'>{html.escape(files)}</td></tr>"
    for i, c, t, root, fix, files in FIXED)

ROWS_CLEAN = "".join(
    f"<tr><td class='mono'>{html.escape(k)}</td><td class='mono'>{html.escape(n)}</td>"
    f"<td>{html.escape(r)}</td><td>{html.escape(s)}</td></tr>"
    for k, n, r, s in CLEANUP)

ROWS_OPEN = "".join(
    f"<tr><td class='mono'>{html.escape(i)}</td><td>{html.escape(t)}</td>"
    f"<td class='small'>{html.escape(b)}</td><td>{html.escape(w)}</td><td>{html.escape(s)}</td></tr>"
    for i, t, b, w, s in OPEN)

ROWS_GATES = "".join(
    f"<tr><td class='mono small'>{html.escape(n)}</td><td class='mono'>{html.escape(r)}</td>"
    f"<td><span class='tag {'ok' if 'PASS' in v else 'warn'}'>{html.escape(v)}</span></td>"
    f"<td class='small'>{html.escape(o)}</td></tr>"
    for n, r, v, o in GATES)

sev_counts = {s: sum(1 for x in FIXED if x[1] == s) for s in ("P0", "P1", "P2")}
max_sev = max(sev_counts.values()) or 1
bars = "".join(
    f"<div class='bar-row'><div class='bar-label'>{s}</div>"
    f"<div class='bar-track'><div class='bar bar-{s.lower()}' style='width:{sev_counts[s]/max_sev*100:.0f}%'></div></div>"
    f"<div class='bar-val'>{sev_counts[s]}</div></div>"
    for s in ("P0", "P1", "P2"))

HTML = f"""<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>两周审计总结 · 2026-12-08 → 2026-12-14（W50）</title>
<style>
:root{{--bg:#0f1115;--panel:#171a21;--line:#252a34;--fg:#e6e9ef;--mut:#98a2b3;
--ok:#2ecc71;--warn:#f39c12;--bad:#e74c3c;--p0:#e74c3c;--p1:#f39c12;--p2:#3498db;--acc:#6ea8fe}}
*{{box-sizing:border-box}}
body{{margin:0;padding:32px 20px;background:var(--bg);color:var(--fg);
font:15px/1.65 -apple-system,BlinkMacSystemFont,"PingFang SC","Hiragino Sans GB",sans-serif}}
.wrap{{max-width:1180px;margin:0 auto}}
h1{{font-size:26px;margin:0 0 6px}} h2{{font-size:19px;margin:34px 0 12px;padding-bottom:8px;border-bottom:1px solid var(--line)}}
.sub{{color:var(--mut);font-size:13px;margin-bottom:22px}}
.grid{{display:grid;grid-template-columns:repeat(auto-fit,minmax(190px,1fr));gap:12px;margin-bottom:8px}}
.card{{background:var(--panel);border:1px solid var(--line);border-radius:10px;padding:16px 18px}}
.card .n{{font-size:30px;font-weight:700;line-height:1.2}}
.card .l{{color:var(--mut);font-size:12.5px;margin-top:4px}}
.card.ok .n{{color:var(--ok)}} .card.warn .n{{color:var(--warn)}} .card.acc .n{{color:var(--acc)}}
table{{width:100%;border-collapse:collapse;background:var(--panel);border-radius:10px;overflow:hidden;font-size:13.5px}}
th,td{{padding:9px 11px;text-align:left;border-bottom:1px solid var(--line);vertical-align:top}}
th{{background:#1e222b;color:var(--mut);font-weight:600;font-size:12.5px}}
tr:last-child td{{border-bottom:none}}
.mono{{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:12.5px}}
.small{{font-size:12.5px;color:var(--mut)}}
.tag{{display:inline-block;padding:1px 8px;border-radius:20px;font-size:11.5px;font-weight:600}}
.tag.p0{{background:rgba(231,76,60,.16);color:#ff8a7a}}
.tag.p1{{background:rgba(243,156,18,.16);color:#ffc978}}
.tag.p2{{background:rgba(52,152,219,.16);color:#8ecbf5}}
.tag.ok{{background:rgba(46,204,113,.16);color:#7fe0a8}}
.tag.warn{{background:rgba(243,156,18,.16);color:#ffc978}}
.bar-row{{display:flex;align-items:center;gap:12px;margin:7px 0}}
.bar-label{{width:34px;font-size:13px;color:var(--mut)}}
.bar-track{{flex:1;height:16px;background:#1e222b;border-radius:8px;overflow:hidden}}
.bar{{height:100%;border-radius:8px}}
.bar-p0{{background:var(--p0)}} .bar-p1{{background:var(--p1)}} .bar-p2{{background:var(--p2)}}
.bar-val{{width:26px;text-align:right;font-weight:700}}
.note{{background:var(--panel);border:1px solid var(--line);border-left:3px solid var(--acc);
border-radius:8px;padding:12px 16px;margin-top:14px;font-size:13.5px}}
footer{{margin-top:38px;padding-top:14px;border-top:1px solid var(--line);color:var(--mut);font-size:12.5px}}
</style></head><body><div class="wrap">

<h1>两周修正任务审计与完善 · 总结</h1>
<div class="sub">
窗口 2026-12-08 → 2026-12-14（W50）｜仓 <span class="mono">llm-gateway-go</span>｜
基线 <span class="mono">origin/main = aa404053c6</span>（2026-12-14 20:5x+08）｜
生产侧动作＝<b>零</b>（零部署、零容器重启、零生产写）
</div>

<div class="grid">
  <div class="card ok"><div class="n">8</div><div class="l">已修缺陷（P0×{sev_counts['P0']} / P1×{sev_counts['P1']} / P2×{sev_counts['P2']}）</div></div>
  <div class="card acc"><div class="n">30</div><div class="l">改动文件（+1097 / −57）</div></div>
  <div class="card acc"><div class="n">4</div><div class="l">本轮提交（已推 origin/main 与 github 镜像）</div></div>
  <div class="card warn"><div class="n">12</div><div class="l">清理对象（分支/worktree/ref）</div></div>
  <div class="card warn"><div class="n">8</div><div class="l">遗留项（含 1 条既有红）</div></div>
</div>

<h2>一、缺陷严重度分布</h2>
{bars}
<div class="note">
<b>口径</b>：全部读数为 2026-12-14 20:0x–20:5x+08 实测，
每条附复算命令或来源日志；<b>事实 / 推断 / 不确定</b> 分层标注见「本周审核目标」台账
<span class="mono">docs/audit/weekly-audit-goals-2026-W50.md</span>。
</div>

<h2>二、已修缺陷明细</h2>
<table><thead><tr><th>#</th><th>级别</th><th>现象</th><th>根因</th><th>修复</th><th>文件</th></tr></thead>
<tbody>{ROWS_FIXED}</tbody></table>

<h2>三、分支 / worktree / ref 清理</h2>
<table><thead><tr><th>类别</th><th>对象</th><th>判定依据</th><th>处置</th></tr></thead>
<tbody>{ROWS_CLEAN}</tbody></table>

<h2>四、门禁读数</h2>
<table><thead><tr><th>命令</th><th>读数</th><th>结论</th><th>是否本轮引入</th></tr></thead>
<tbody>{ROWS_GATES}</tbody></table>

<h2>五、遗留项台账</h2>
<table><thead><tr><th>#</th><th>遗留</th><th>阻塞原因</th><th>谁能定</th><th>状态</th></tr></thead>
<tbody>{ROWS_OPEN}</tbody></table>

<div class="note">
<b>本轮没有做到的事（如实登记）</b>：
① 零生产写、零部署、零容器重启 —— 全程只读生产；
② L2 的 i18n 分支未合入 main（已保全为 tag，等属主决定）；
③ L7 索引陈旧 + 死链未修（登记待下轮）；
④ 未做跨 49 仓普查 —— 那是 12-05 那份台账的口径，本轮范围已声明不含。
</div>

<footer>
生成：2026-12-14 两周审计轮（LLM-Gateway-Go W50）｜
配套台账 <span class="mono">docs/audit/weekly-audit-goals-2026-W50.md</span>｜
留存刷新记录 <span class="mono">docs/ia-preview/s14359-retention-refresh-audit-record.md</span>｜
引用须带测量时点
</footer>
</div></body></html>
"""

OUT.parent.mkdir(parents=True, exist_ok=True)
OUT.write_text(HTML, encoding="utf-8")
print(f"wrote {OUT} ({OUT.stat().st_size} bytes)")

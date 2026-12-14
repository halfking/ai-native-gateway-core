#!/usr/bin/env python3
"""生成 W51 两周审计总结 HTML（图表 + 遗留项）。

用法：python3 -I scripts/audit/gen_w51_audit_summary_html.py <输出路径>

★ 同 W50 的口径：★ 每个读数都在台账里附了复算命令 ★
 本文件是**纯数据渲染**（★ 缺陷表 / 清理表 / 门禁表 / 遗留表都是常量 ★）
   ⇒ 重跑本脚本必然产出**逐字相同**的 HTML（★ 可复算 ★）。
"""
import html
import sys
from pathlib import Path

OUT = Path(sys.argv[1] if len(sys.argv) > 1 else "docs/audit/weekly-audit-2026-W51.html")

FIXED = [
    ("F1", "P1", "L2：唯一副本的 i18n 分支原样合入会引入 5 处界面缺陷",
     "probe/audit/06-cursor-three-tier-quota-i18n 是 2026-12-06 的旧快照；只取其自身 16 文件改动后，"
     "4 处调用点不传 {name}、1 处不传 {mode} ⇒ vue-i18n v9 渲染成空括号；es-ES 版另有「inquilinoactual」粘连缺空格",
     "裁决丢弃；tag archive/probe-cursor-three-tier-quota-i18n-20261214 保留在 origin 供回溯；"
     "并删除本地 probe ref（同 SHA 被 tag 覆盖）",
     "（无代码改动）"),
    ("F2", "P2", "主索引 2 条死链",
     "audit/2026-12-04-weekly-audit-objectives.md 已搬进归档但入链未改；"
     "audit-patterns/data-consistency.md 被索引列出却从未存在",
     "修指向归档新路径；新建 data-consistency.md（基于仓内真实案例 L367/L395/L385 + 统计口径分析）",
     "docs/audit-master-index.md, docs/audit-patterns/data-consistency.md"),
    ("F3", "P1", "主索引日期与月归档计数陈旧",
     "「最后更新 2026-12-04」；12 月标 6 份、11 月标 46 份、总计 110 份；"
     "且把「月归档」与「工作区审计产物」两类混在一起计数",
     "全部改为实测值并逐项标注取数命令；两类分开计数并说明口径",
     "docs/audit-master-index.md"),
    ("F4", "P2", "主索引的「整合计划」是一份已过期的未执行指令",
     "§待整合文档 仍写着「46 → 52」等从未执行的阶段指令、状态标「待迁移」；"
     "复核发现 6 份 HANDOFF 其实早已迁到 docs/archive-reports/",
     "改写为复核结论表（逐项标注实际状态）；登记根目录仍留3 份在用 HANDOFF ⇒ 禁用通配忽略",
     "docs/audit-master-index.md"),
    ("F5", "P2", "docs 根目录仍散落 12 份历史审计档",
     "W50「根目录已无 12h 散落档」的结论只覆盖 12小时内修订审计-* 一种命名；"
     "另 3 种命名（24h审计第N轮-* / 24小时内修订审计-* / 96小时内修订审计-*）漏掉",
     "git mv 至按月归档（11份 → 2026-10、1 份 → 2026-11），正文零改动；"
     "台账 12 条路径+sha 重钉；门禁源码 2 处硬编码路径跟进；73 处纯文本溯源标注用路径映射表承载",
     "docs/audit-archives/2026-10/, docs/audit-archives/2026-11/"),
    ("F6", "P2", "行号真错基线漏登 2 条既有真错",
     "搬移后台账 sha 改指新树；新树里的主档 AGENTS.md 是归档压缩后的 524 行版本"
     "（旧树 16182 行）⇒ 96h 文档里 AGENTS.md:4735 / :14147 两处既有陈旧引用显形为越界",
     "按「活豁免」纪律补登 2 条；探针实测对拍：真错 66 / 基线 60 ⇒ 新增 2、不再越界 0",
     "scripts/tools/docs_snapshot_line_baseline.tsv"),
]

CLEANUP = [
    ("ref", "codeup/ia/s14359-refresh",
     "已是 origin/main 的祖先（merge-base --is-ancestor = true）；远端已无该分支（ls-remote --heads codeup 只返回 main）",
     "已删（陈旧跟踪引用）"),
    ("ref", "probe/audit/06-cursor-three-tier-quota-i18n",
     "与 tag archive/probe-cursor-three-tier-quota-i18n-20261214 同 SHA ⇒ tag 已在 origin ⇒ 内容有唯一副本",
     "已删（tag 覆盖）"),
    ("文档", "12 份 24h/96h 历史审计档",
     "docs/ 根目录只应留当前口径文档；散落档一律归 docs/audit-archives/YYYY-MM/",
     "已归档（正文零改动）"),
    ("文档", "weekly-audit-goals-2026-W50.md",
     "已被 W51 台账取代", "已归档至 docs/audit-archives/2026-12/"),
    ("分支", "docs/readme-refresh-20261214 + worktree llm-gateway-go-readme-20261214",
     "并行车道 22:56 刚提交（领先 main 1 笔、README 改动 +175/−1170）、工作树干净 ⇒ 在途工作",
     "不处置（只登记 L10）"),
]

OPEN = [
    ("L1", "lifecycle.usage_facts_ttl_days 生产侧仍无登记（R7 实测 = 0）⇒ usage_facts 族无界增长",
     "需部署", "部署授权", "待拍板"),
    ("L2", "唯一副本的 i18n 对齐改动（probe/audit/06-cursor-three-tier-quota-i18n）",
     "—", "—", "✅ 已裁决丢弃（tag 保留在 origin）"),
    ("L3", "route_incident_events 留存 worker 零生产调用方（形态 B）",
     "属主决策；当前数据下接线无收益", "属主", "待拍板"),
    ("L4", "session_summaries 归档器从未归档 ⇒ trimmer 每轮删 0 行（形态 C）", "属主决策", "属主", "待拍板"),
    ("L5", "ursm_node_snapshot_min 迁移 830 为 manual-by-design ⇒ 新装库必重现 bloat", "属主未拍板", "属主", "待拍板"),
    ("L6", "登记册陈旧度上限 45 天 ⇒ 下次刷新死线 2026-12-28", "到期需再跑只读脚本", "轮次机制", "已排期"),
    ("L7", "主索引死链 + 陈旧日期", "—", "本车道", "✅ 已修（F2/F3）"),
    ("L8", "TestAdminSQLDoesNotReferenceUndeliveredSchema 在 admin 包仍红",
     "366_subscription_plans.sql 未投递族；豁免表已认领（到期 2027-01-10）", "并行车道", "既有红"),
    ("L9", "主索引月归档计数陈旧", "—", "本车道", "✅ 已修（F3）"),
    ("L10", "并行车道在途分支 docs/readme-refresh-20261214（8d5cbdcfef）与 worktree 未入 main",
     "在途工作不处置", "属主", "待拍板"),
    ("L11", "根目录仍留 3 份在用的 HANDOFF（20261206 / AUDIT-2026-12-03 / THREE-TIER-QUOTA-SESSION3）",
     "逐份确认可归档前不得一刀切", "属主", "待拍板"),
    ("L12", "docs/AUDIT_DOCS_MOVED.md 重定向说明 / .gitignore 的 HANDOFF 规则",
     "重定向说明本轮已建；.gitignore 规则需先解 L11", "本车道", "🟡 部分完成"),
]

GATES = [
    ("go build ./...", "0", "PASS", "—"),
    ("go vet ./...", "0", "PASS", "—"),
    ("gofmt -l（改动的 .go）", "0 行输出", "PASS", "—"),
    ("npx vitest run src/i18n/callSitePlaceholderArgs.test.ts（main 基线）", "6/6 PASS、0 违例", "PASS", "—"),
    ("同上（叠加 tag 的 16 个 locale 文件后）", "FAIL，5 处违例", "负控（F1 的证据）", "✅ 本轮有意触发"),
    ("go test ./scripts/ursmcheck -run 'TestDocsSnapshot' -count=1", "ok 13.3s", "PASS", "否"),
    ("go test ./scripts/ursmcheck -run 'TestAgentsMd' -count=1", "ok 6.9s", "PASS", "否"),
    ("go test ./scripts/ursmcheck -run 'TestSectionNumber' -count=1", "ok 1.2s", "PASS", "否（F5 连带修好）"),
    ("python3 scripts/tools/docs_snapshot_line_probe.py 0<明细>",
     "真错 66 / 基线 60 ⇒ 新增 2、不再越界 0", "对拍一致", "补登 2 条后归零"),
    ("go test ./admin（全包）", "1 红：TestAdminSQLDoesNotReferenceUndeliveredSchema", "既有红（豁免认领）",
     "否（origin/main 纯树复现同样红）"),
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
    f"<td class='small'>{html.escape(b)}</td><td class='small'>{html.escape(w)}</td><td>{html.escape(s)}</td></tr>"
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
<title>两周审计总结 · 2026-12-08 → 2026-12-14（W51 收尾轮）</title>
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
窗口 2026-12-08 → 2026-12-14（<b>W51 收尾轮</b>）｜仓 <span class="mono">llm-gateway-go</span>｜
基线 <span class="mono">origin/main = c8c6d19789</span>（2026-12-14 21:36+08）｜
生产侧动作＝<b>零</b>（零部署、零容器重启、零生产写）
</div>

<div class="grid">
  <div class="card ok"><div class="n">{len(FIXED)}</div><div class="l">已修缺陷（P0×{sev_counts['P0']} / P1×{sev_counts['P1']} / P2×{sev_counts['P2']}）</div></div>
  <div class="card acc"><div class="n">13</div><div class="l">归档文档（12 份散落档 + W50 台账）</div></div>
  <div class="card acc"><div class="n">3</div><div class="l">新增文档（模式文档 / 重定向说明 / 本 HTML）</div></div>
  <div class="card warn"><div class="n">2</div><div class="l">清理对象（陈旧 ref）</div></div>
  <div class="card warn"><div class="n">{len(OPEN)}</div><div class="l">遗留项（含 1 条既有红）</div></div>
</div>

<h2>一、缺陷严重度分布</h2>
{bars}
<div class="note">
<b>口径</b>：全部读数为 2026-12-15 00:2x+08 实测，
每条附复算命令或来源日志；<b>事实 / 推断 / 不确定</b> 分层标注见「本周审核目标」台账
<span class="mono">docs/audit/weekly-audit-goals-2026-W51.md</span>。
</div>

<h2>二、已修缺陷明细</h2>
<table><thead><tr><th>#</th><th>级别</th><th>现象</th><th>根因</th><th>修复</th><th>文件</th></tr></thead>
<tbody>{ROWS_FIXED}</tbody></table>

<h2>三、清理与归档</h2>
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
② L1 / L3 / L4 / L5 未处置 —— 属主决策项或需部署授权；
③ L10 并行车道在途工作未处置 —— 只登记；
④ 未做跨 49 仓普查 —— 那是 12-05 那份台账的口径，本轮范围已声明不含；
⑤ 窗口说明：W51 是<b>W50 窗口的收尾轮</b>，下一个真正的窗口是 12-15 → 12-21。
</div>

<footer>
生成：2026-12-15 两周审计轮（LLM-Gateway-Go W51）｜
配套台账 <span class="mono">docs/audit/weekly-audit-goals-2026-W51.md</span>｜
路径重定向 <span class="mono">docs/AUDIT_DOCS_MOVED.md</span>｜
引用须带测量时点
</footer>
</div></body></html>
"""

OUT.parent.mkdir(parents=True, exist_ok=True)
OUT.write_text(HTML, encoding="utf-8")
print(f"wrote {OUT} ({OUT.stat().st_size} bytes)")

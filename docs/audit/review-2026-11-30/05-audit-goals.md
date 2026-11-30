# 双周审计轮审核目标（2026-11-30）

## 目标来源

常规 5 阶段（同步/分支/工作树/文档/提交审计）全部无异常 ⇒ **真实问题不在仓库里，在 CI 上**。

## 审核目标清单（按优先级）

### P0 — CI 连续 58 天全红的 9 个根因

| ID | 目标 | 根因一句话 | 状态 |
|---|---|---|---|
| A1 | audit-guards-ci 结构性失败 | workflow 级 concurrency 用了 `matrix`（该上下文只在 job 级可用） | ✅ 修（下移到 job 级） |
| A2 | Lint job 从未跑过 lint | golangci-lint-action@v6 不支持 golangci-lint v2 | ✅ 修（升 @v7） |
| A3 | verify-ci pnpm 作业从未装上 pnpm | Setup Node(cache:pnpm) 排在 Setup pnpm 之前 | ✅ 修（调换步序） |
| A4 | Secret Scanner 155 个误报 BLOCK | CI 少 `--baseline`；且 `--mode=strict` 让门不可能绿 | ✅ 修（补参数＋改 normal＋逐条处理真问题） |
| A5 | 4 个已知 CVE 未修 | go.mod 钉着有漏洞的间接依赖版本 | ✅ 修（升级＋vendor＋钉 govulncheck） |
| A7 | 3 个本地门在尖端就红 | rowsguard 3 处缺终止检查；D07 登记 wantHits 过期；D17 量具盲区 | ✅ 修（3 处均带负控） |
| A9 | 上游编译门负控臂恒红 | overlay target 路径按 `PWD` 解析而非 cwd | ✅ 修（`PWD=<root>` 对齐） |

### P1

| ID | 目标 | 状态 |
|---|---|---|
| A6 | 时区依赖的测试在 UTC runner 恒红 | ✅ 修（判据内自钉时区，3 时区负控均红） |
| A8 | admin 聚合读面守卫的两个洞 | ✅ 修（socket 超时判定＋slogCaller 锚点，2 个负控均确认） |

### Phase B — 只登记不实施

| ID | 事项 | 原因 |
|---|---|---|
| B-5 | admin 错误分类全族迁移 |真实残留 352 处/117 handler ⇒ owner 决策 |
| 洞A | ctx.Err()==DeadlineExceeded 判定 | 加它本身在生产是空操作 ⇒ 并入 B-5 |
| 兄弟守卫 | writeLookupErr(27) / writeAnalyticsQueryErr(4) / writeAnalyticsDetailErr(2) | 对外 API 语义变更 ⇒ 契约决策 |
| 载体缺口 | .workflow/main-verify.yml 不含 scan-secrets/govulncheck/全量测试 | 需知 runner 预算 |
| — | 远端分支删除 / D-12 请求体上限 / 根目录 48 份 md | owner 权限 / 契约决策 / 既有遗留债 |

## 验收口径

每处修复必须有：**① 正向读数 ② 负控（摘掉即精确红、还原即绿）③ 复跑归位**。

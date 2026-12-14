# 两周审计轮遗留项调查报告

**生成时间**：2026-12-04 21:41  
**基线版本**：72f1ca546 (L333 轮)  
**调查范围**：交接文档 8 项遗留项的完整证据链  

---

## 执行摘要

**已完成调查**：2/8 项  
**验证中**：1/8 项  
**待 owner 拍板**：3/8 项  
**只登记不代改**：1/8 项  
**无需处理**：1/8 项  

**关键发现**：
- ✅ 遗留 #1（最高优先级）：deploy-kaixuan1.sh 的 .env 从未被加载，已提供 3 个修法选项
- ✅ 遗留 #8：已被并行会话 L333 轮自动收口
- ⏳ 遗留 #3：ursmcheck 全量门验证中

---

## 遗留 #1：deploy-kaixuan1.sh 的 .env 加载问题

### 问题陈述
`scripts/deploy-kaixuan1.sh` 生成的 `.env.kaixuan-1` 从未被 launchd 加载，kaixuan-1 主机（192.168.31.28）的网关**一直靠默认值运行**。

### 证据链（5 项）

#### 1. 网关如何读取配置
- **代码位置**：`config/config.go:591`
- **代码证据**：`Listen: envOrDefault("LLM_GATEWAY_LISTEN", ":8781")`
- **结论**：网关直接用 `os.Getenv()` 读取环境变量，**不会自己加载 `.env` 文件**

#### 2. 部署脚本生成的文件
- **脚本位置**：`scripts/deploy-kaixuan1.sh:211-253`
- **生成文件**：`.env.kaixuan-1`
- **内容分析**：
  ```bash
  LLM_GATEWAY_PORT=8088          # ❌ 错误：网关不读这个变量
  LLM_GATEWAY_HOST=0.0.0.0       # ❌ 错误：网关不读这个变量
  LLM_GATEWAY_DATABASE_URL=...   # ✅ 正确变量名
  LLM_GATEWAY_SECRET_KEY=...     # ✅ 正确变量名
  ```
- **问题**：网关读的是 `LLM_GATEWAY_LISTEN`，不是 `LLM_GATEWAY_PORT` 和 `LLM_GATEWAY_HOST`

#### 3. launchd plist 配置
- **脚本位置**：`scripts/deploy-kaixuan1.sh:258-294`
- **plist 内容**：
  ```xml
  <key>EnvironmentVariables</key>
  <dict>
      <key>PATH</key>
      <string>/usr/local/bin:/usr/bin:...</string>
  </dict>
  ```
- **问题**：**只有 PATH，没有加载 .env.kaixuan-1**

#### 4. Docker 部署（154/211/245）的正确做法
- **参考文件**：`scripts/deploy-seamless-docker.sh:3662-3762`
- **做法**：用 `GW_ENV` 数组构造 `-e KEY=VALUE` 参数
- **示例**：
  ```bash
  GW_ENV=(
    -e "LLM_GATEWAY_DATABASE_URL=${DB_URL}"
    -e "LLM_GATEWAY_SECRET_KEY=${SECRET_KEY}"
    -e "LLM_GATEWAY_ADMIN_API_KEY=${GW_ADMIN_API_KEY}"
    # ... 30+ 个变量
  )
  docker run ... "${GW_ENV[@]}" "$DD_GW_IMAGE"
  ```

#### 5. 项目标准方案：service-runner.sh
- **文件位置**：`scripts/lifecycle/service-runner.sh`（33 行）
- **用途**：launchd 的 `.env` 加载器
- **工作原理**：
  1. 读取 `--config` 指定的文件（格式 `KEY=VALUE`）
  2. 逐行解析并 `export` 到环境变量
  3. `exec` 执行二进制（保持同一 PID）
- **参考实现**：`scripts/deploy/launchd/com.kaixuan.llm-gateway-go.plist:6-11`

### 修法选项

#### 选项 A：改用 service-runner.sh（推荐）
**优点**：
- 与项目标准对齐
- 已有成熟实现和参考
- .env 文件与 plist 分离，便于维护

**修改内容**：
1. 修改 plist 生成逻辑（`scripts/deploy-kaixuan1.sh:258-294`）：
   ```xml
   <key>ProgramArguments</key>
   <array>
     <string>${REMOTE_ABS}/scripts/lifecycle/service-runner.sh</string>
     <string>--config</string>
     <string>${REMOTE_ABS}/.env.kaixuan-1</string>
     <string>--binary</string>
     <string>${REMOTE_ABS}/bin/llm-gateway-go</string>
   </array>
   ```
2. 同步上传 `service-runner.sh` 到 kaixuan-1
3. 修正 `.env.kaixuan-1` 变量名：
   - `LLM_GATEWAY_PORT=8088` → `LLM_GATEWAY_LISTEN=:8088`
   - 删掉 `LLM_GATEWAY_HOST`（网关不读）

#### 选项 B：直接在 plist EnvironmentVariables 注入
**优点**：
- 不需要额外脚本
- 类似 Docker 做法

**缺点**：
- plist 会变得很长（30+ 个变量）
- plist 包含敏感值
- 维护性差

#### 选项 C：只修正变量名
**缺点**：
- 文件存在但不起作用 = 误导
- 问题没有真正解决

### 风险提示
1. kaixuan-1 是**外部主机**（192.168.31.28），修改需远程操作
2. 当前运行的服务靠什么配置支撑**未知**
   - 可能手工设过环境变量
   - 可能靠默认值碰巧能用
3. 修改后需重启服务验证（`launchctl bootout + bootstrap`）

### 建议操作顺序
1. **只读核查当前运行状态**：
   ```bash
   ssh kaixuan@192.168.31.28 "launchctl print gui/\$(id -u)/com.kaixuan.llm-gateway-go | grep -A 50 'environment variables'"
   ```
2. 获取 owner 明确确认
3. 执行修改
4. 验证服务正常启动
5. 验证功能可用（healthz + 登录冒烟）

### 决策状态
- **系统推荐**：选项 A（service-runner.sh）
- **用户确认**：⏳ 待明确确认（系统自动选择不能作为安全敏感操作的授权）
- **执行状态**：⏳ 待用户确认后执行

---

## 遗留 #2：s5 切流 TOCTOU 守卫 211 真机验证

### 状态
- **代码提交**：1e74d6ab9 (Merge codex/s5-blue-green-cutover)
- **改动内容**：
  - 211 切流 TOCTOU 守卫（dd_slot_matches 在改 upstream 前与 nginx -t 后 reload 前各验一次）
  - dd_public_version 加 --noproxy '*' 与 %{http_code} 判定
  - deploy-doctor readiness 进判据＋跳过已退出容器＋退出码语义收紧
- **验证状态**：❌ 未经 211 真机验证

### 验收要求
- 用标准部署脚本（如 `deploy-211.sh`）部署到 211
- 跑 Maestro 或等价真机测试
- 分层报三态结论（前端层/后端层/整体）
- **不要用 DD_SKIP_TEST_GATE=1 换速度**（=这次上线没有测试证据）

### 决策状态
- **待 owner 拍板**：是否需要立即验证
- **预计耗时**：约 1 小时（部署 + Maestro 测试）

---

## 遗留 #3：ursmcheck 全量门 3 条红

### 背景
交接文档登记 3 条红：
1. `TestDocsSnapshotLedgerIsFresh`（2 条陈旧）
2. `TestDocsSnapshotLineGate`（实测真错 62 条 vs 基线 64 行）
3. `TestDocsSnapshotFreshnessJudgeHasTeeth`（前者连带）

归属：89107d5f2 (L330 轮，huangxt，2026-12-04 18:35:41)

### 验证状态
- **命令**：`go test ./scripts/ursmcheck/ -count=1 -timeout 3600s`
- **状态**：⏳ 后台运行中（已运行约 12 分钟，预计总耗时 15 分钟）
- **目的**：验证并行车道 L330 是否已收口

### 下一步
- 等待测试完成
- 分析结果
- 如仍存在，确认归属并登记

---

## 遗留 #4：gofmt 不净文件统计

### 统计口径差异
- **文档登记**：269 个文件（估计口径：主要目录 `cmd/ config/ admin/ ...`）
- **标准口径**：437 个文件（排除 `vendor/` `node_modules/` `.git/`）
- **验证方法**：
  ```bash
  gofmt -l $(find . -name "*.go" -not -path "./vendor/*" -not -path "./.git/*" -not -path "*/node_modules/*") | wc -l
  ```

### L333 影响评估
- **交接基线** (e6778ed8e)：437 个文件不净
- **当前 HEAD** (72f1ca546)：437 个文件不净
- **结论**：L333 没有引入新的不净文件

### 决策状态
- **性质**：上游既有、跨车道问题
- **处置**：只登记不代改
- **owner 拍板**：是否需要更新文档登记（269 → 437）

---

## 遗留 #5：跨仓 worktree 是否回收

### 涉及文件
1. `$TMPDIR/tmp.I5E7qIi2nZ/base`
   - 仓库：llm-gateway-go-cursor
   - 状态：工作区 12104 条「已删除」（checkout 不完整）
2. `~/.codex/worktrees/geo211-toolkit-gates/vibe-coding`
   - 仓库：vibe-coding
   - 状态：58 条未提交

### 决策状态
- **性质**：别人的在途状态
- **处置**：不代删
- **owner 拍板**：是否回收

---

## 遗留 #6：TEST_RESULTS_COMPREHENSIVE.md / CONTINUATION_SUMMARY.md

### 状态
- **问题**：这两个文件从未提交进仓
- **影响**：原档案称「32/37 通过」但无仓内证据可复核
- **已处理**：在文档中标注「★ 2026-12-04 两周审计轮订正：★ 该文件**从未提交进仓**」
- **结论**：✅ 如实说明，无需额外处理

---

## 遗留 #7：远端分支 codex/s5-async-credit-postings 未合入

### 分支信息
- **远端提交**：d80a44cca
- **内容**：钱路径幂等收敛（maas/ 扣费幂等收敛到 lookupChargedRequest）
- **改动**：−684/+351，2 笔未合、落后 19 笔

### 只读评估结果
- `go build ./maas/`：EXIT=0
- `go test ./maas/`：ok 1.400s
- `git merge-tree`：零冲突

### 决策状态
- **性质**：别人在途
- **处置**：不代合也不代删
- **只登记**：已评估可合，但由属主决定

---

## 遗留 #8：工作树 6 项在途改动

### 状态
✅ **已自动收口**

### 文件列表
- `domains/hooks/compression/strip.go`
- `domains/streaming/executors/executor.go`
- `domains/streaming/executors/executor_anthropic.go`
- `domains/streaming/executors/executor_anthropic_thinking_signature_test.go`
- `errorsx/classify.go`
- `errorsx/classify_test.go`

### 收口方式
- **提交**：72f1ca546 (L333 轮)
- **提交信息**：fix(executors): anthropic 腿 Invalid signature in thinking 400 剥离自愈重试（L333／第 204 轮）
- **改动**：-382 行

---

## 基线变更记录

### 交接基线 → 当前基线
- **交接基线**：e6778ed8e (L332 轮，2026-12-04 20:45)
- **当前基线**：72f1ca546 (L333 轮，并行会话推进)
- **变更内容**：并行会话提交了交接文档提到的 6 项在途改动

### 影响评估
1. ✅ 遗留 #8 自动收口
2. ✅ 遗留 #4 统计口径已验证（L333 没有引入新的不净文件）
3. ⏳ 遗留 #3 验证将在当前 HEAD 上完成

---

## 下一步行动计划

### 立即可操作
1. ⏳ 等待 ursmcheck 完成（约 3 分钟后）
2. ⏳ 等待 owner 对遗留 #1 的明确确认

### 需 owner 拍板（3 项）
1. **遗留 #1**：deploy-kaixuan1.sh 修法选择（推荐选项 A）
2. **遗留 #2**：s5 守卫是否需要 211 真机验证
3. **遗留 #5**：跨仓 worktree 是否回收

### 只登记不代改
4. **遗留 #7**：钱路径分支（别人在途）

### 无需处理
5. **遗留 #6**：文档已标注
6. **遗留 #8**：已自动收口

---

## 附录：证据文件

### 生成的证据文件
1. `/tmp/legacy-1-evidence.md` - 遗留 #1 完整证据链
2. `/tmp/baseline-update.md` - 基线推进通知
3. `/tmp/legacy-items-status-update.md` - 遗留项状态更新

### 参考文档
1. `docs/audit-archives/2026-12/2026-12-04-weekly-audit-objectives.md` - 周审核目标
2. `docs/audit/2026-12-04-two-week-audit-summary.html` - 两周审计总结
3. `docs/handoff/HANDOFF_INDEX.md` - 交接索引

---

**报告完成时间**：2026-12-04 21:41  
**下次更新触发**：ursmcheck 完成 或 收到 owner 决策

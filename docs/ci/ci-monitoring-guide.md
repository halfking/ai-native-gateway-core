# CI监控与报告指南

**更新时间**: 2026-12-28  
**工作流**: full-test-suite.yml

---

## 一、快速开始

### 1.1 监控最新CI运行

```bash
# 获取最新运行状态
bash scripts/monitor-ci-status.sh

# 等待运行完成后生成报告
bash scripts/monitor-ci-status.sh --wait

# 监控特定工作流
bash scripts/monitor-ci-status.sh --workflow=verify-ci.yml
```

**输出位置**: `ci-reports/ci-report-YYYYMMDD-HHMMSS.md`

### 1.2 使用GitHub CLI查看状态

```bash
# 安装GitHub CLI（如果尚未安装）
brew install gh  # macOS
# 或
sudo apt install gh  # Ubuntu/Debian

# 认证
gh auth login

# 查看最新运行
gh run list --workflow=full-test-suite.yml --limit=5

# 查看特定运行详情
gh run view <run-id>

# 查看运行日志
gh run view <run-id> --log

# 下载产物
gh run download <run-id>
```

---

## 二、监控方法

### 2.1 GitHub Web界面

**访问路径**:
1. 打开仓库页面
2. 点击顶部的 **Actions** 标签
3. 在左侧选择 **Full Test Suite with Coverage**
4. 查看运行列表和状态

**状态指示**:
- 🟡 **黄色圆圈**: 运行中
- ✅ **绿色勾**: 成功
- ❌ **红色叉**: 失败
- ⚫ **灰色圆圈**: 已取消

### 2.2 使用脚本监控

**基本监控**:
```bash
cd /path/to/llm-gateway-go-cursor
bash scripts/monitor-ci-status.sh
```

**输出示例**:
```
[INFO] CI Status Monitor
[INFO] Workflow: full-test-suite.yml
[STEP] Fetching latest workflow run...
[INFO] Found run ID: 12345678
[INFO] Status: in_progress
[INFO] Conclusion: in_progress
[STEP] Generating execution report...
[INFO] Report saved to: ci-reports/ci-report-20261228-220000.md
[WARN] Artifacts not available yet (workflow still running)
[INFO] Monitoring complete
```

**等待完成**:
```bash
bash scripts/monitor-ci-status.sh --wait
```

这会每30秒轮询一次，直到工作流完成。

### 2.3 使用GitHub CLI监控

**实时监控**:
```bash
# 获取最新运行ID
RUN_ID=$(gh run list --workflow=full-test-suite.yml --limit=1 --json databaseId -q '.[0].databaseId')

# 监控状态
gh run watch $RUN_ID

# 查看日志（实时）
gh run view $RUN_ID --log-failed  # 仅失败的作业
gh run view $RUN_ID --log          # 所有日志
```

**获取状态**:
```bash
# JSON格式
gh run list --workflow=full-test-suite.yml --limit=1 --json status,conclusion,createdAt

# 表格格式
gh run list --workflow=full-test-suite.yml --limit=10
```

---

## 三、报告解读

### 3.1 报告结构

生成的报告包含以下部分：

```markdown
# CI Execution Report

## Summary
- 运行ID、状态、结论
- 分支、触发事件
- 时间戳

## Jobs Status
- 每个作业的详细状态
- 开始和完成时间
- 结论（success/failure/cancelled）

## Artifacts
- 可下载的产物列表
- 下载命令

## Next Steps
- 基于结果的建议操作
```

### 3.2 状态含义

**工作流状态**:
- `queued`: 已排队，等待runner
- `in_progress`: 正在运行
- `completed`: 已完成

**结论**:
- `success`: 所有作业成功
- `failure`: 至少一个作业失败
- `cancelled`: 被取消
- `skipped`: 被跳过
- `timed_out`: 超时

### 3.3 作业状态解读

**go-tests**:
- ✅ Success: 所有Go测试通过
- ❌ Failure: 检查日志中的测试失败详情

**security-tests**:
- ✅ Success: 10/10安全测试通过
- ❌ Failure: 安全脱敏问题，查看日志

**frontend-tests**:
- ✅ Success: 所有前端测试通过
- ❌ Failure: 检查组件测试失败

**compile-verification**:
- ✅ Success: 编译成功
- ❌ Failure: 编译错误，查看构建日志

---

## 四、下载和分析产物

### 4.1 下载所有产物

```bash
# 获取运行ID
RUN_ID=$(gh run list --workflow=full-test-suite.yml --limit=1 --json databaseId -q '.[0].databaseId')

# 下载所有产物
mkdir -p ci-artifacts-$RUN_ID
cd ci-artifacts-$RUN_ID
gh run download $RUN_ID
cd ..
```

### 4.2 分析Go覆盖率

```bash
# 解压
unzip go-coverage/coverage-go.zip -d go-coverage-extracted

# 查看摘要
tail -1 go-coverage-extracted/coverage-go-summary.txt

# 在浏览器中打开HTML报告
open go-coverage-extracted/coverage-go.html  # macOS
xdg-open go-coverage-extracted/coverage-go.html  # Linux
```

**关注指标**:
- 总覆盖率 (目标 ≥80%)
- 未覆盖函数 (0.0%)
- 关键包覆盖率

### 4.3 分析前端覆盖率

```bash
# 解压
unzip frontend-coverage/frontend-coverage.zip -d frontend-coverage-extracted

# 查看报告
open frontend-coverage-extracted/coverage/index.html
```

**关注指标**:
- 语句覆盖率 (Statements)
- 分支覆盖率 (Branches)
- 函数覆盖率 (Functions)
- 行覆盖率 (Lines)

### 4.4 查看安全测试结果

```bash
# 解压
unzip security-test-results/security-test-results.zip -d security-results

# 查看日志
cat security-results/.test-output/*/test.log
```

---

## 五、故障诊断

### 5.1 CI运行失败

**步骤1: 确定失败的作业**
```bash
gh run view <run-id> --json jobs -q '.jobs[] | select(.conclusion=="failure") | .name'
```

**步骤2: 查看失败日志**
```bash
gh run view <run-id> --log-failed
```

**步骤3: 本地复现**
```bash
# 切换到失败的提交
git checkout <commit-sha>

# 本地运行相同测试
bash scripts/run-full-test-suite.sh
```

### 5.2 常见失败原因

**Go测试失败**:
- 检查: 数据库迁移是否最新
- 检查: 环境变量配置
- 检查: 依赖版本冲突

**前端测试失败**:
- 检查: package.json依赖
- 检查: Node版本兼容性
- 检查: 组件快照是否过期

**编译失败**:
- 检查: Go版本 (要求1.27.5)
- 检查: 语法错误
- 检查: 导入路径

### 5.3 CI特定问题

**缓存问题**:
```bash
# 清理工作流缓存
gh cache delete --all

# 重新运行工作流
gh run rerun <run-id>
```

**权限问题**:
- 检查仓库的Actions权限设置
- 检查GITHUB_TOKEN权限
- 检查secrets配置

**超时问题**:
- 检查timeout-minutes设置
- 识别慢测试
- 优化测试执行

---

## 六、自动化监控

### 6.1 设置通知

**GitHub通知**:
1. 进入仓库 Settings → Notifications
2. 配置Actions失败通知
3. 选择通知方式（Email/Slack）

**使用GitHub App**:
- 安装GitHub Mobile应用
- 启用推送通知
- 实时接收CI状态

### 6.2 集成Slack

**方法1: GitHub Actions集成**
在工作流中添加通知步骤：
```yaml
- name: Notify Slack
  if: always()
  uses: 8398a7/action-slack@v3
  with:
    status: ${{ job.status }}
    webhook_url: ${{ secrets.SLACK_WEBHOOK }}
```

**方法2: GitHub Slack App**
1. 在Slack工作区安装GitHub应用
2. 订阅仓库通知：`/github subscribe owner/repo`
3. 配置通知过滤

### 6.3 定时检查脚本

创建cron任务检查CI状态：
```bash
# 编辑crontab
crontab -e

# 添加每小时检查
0 * * * * cd /path/to/repo && bash scripts/monitor-ci-status.sh > /tmp/ci-status.log 2>&1
```

---

## 七、最佳实践

### 7.1 监控频率

- **开发阶段**: 每次push后立即检查
- **PR阶段**: 每个PR的CI必须通过
- **发布前**: 完整验证所有测试和覆盖率

### 7.2 报告保存

```bash
# 为重要运行保存报告
bash scripts/monitor-ci-status.sh
cp ci-reports/ci-report-*.md docs/ci/historical-reports/

# 保存覆盖率趋势
gh run download <run-id> -n go-coverage
cp coverage-go-summary.txt coverage-history/coverage-$(date +%Y%m%d).txt
```

### 7.3 覆盖率追踪

创建覆盖率趋势图：
```bash
# 提取覆盖率百分比
for file in coverage-history/*.txt; do
    echo "$(basename $file): $(tail -1 $file | awk '{print $NF}')"
done > coverage-trend.txt
```

---

## 八、相关命令速查

```bash
# ==== 监控脚本 ====
bash scripts/monitor-ci-status.sh              # 生成报告
bash scripts/monitor-ci-status.sh --wait       # 等待完成

# ==== GitHub CLI ====
gh run list --workflow=full-test-suite.yml     # 列出运行
gh run view <run-id>                           # 查看详情
gh run view <run-id> --log                     # 查看日志
gh run watch <run-id>                          # 实时监控
gh run download <run-id>                       # 下载产物
gh run rerun <run-id>                          # 重新运行
gh run cancel <run-id>                         # 取消运行

# ==== 快速状态检查 ====
# 最新运行状态
gh run list --workflow=full-test-suite.yml --limit=1 --json status,conclusion

# 失败的作业
gh run view <run-id> --json jobs -q '.jobs[] | select(.conclusion=="failure")'

# 下载最新覆盖率
RUN_ID=$(gh run list --workflow=full-test-suite.yml --limit=1 --json databaseId -q '.[0].databaseId')
gh run download $RUN_ID -n go-coverage

# ==== 本地验证 ====
bash scripts/run-full-test-suite.sh           # 完整测试
bash scripts/run-full-test-suite.sh --skip-db # 跳过数据库
```

---

## 九、附录

### 9.1 报告示例

参见: `docs/ci/example-ci-report.md`

### 9.2 相关文档

- [CI使用指南](full-test-suite-guide.md)
- [测试验证报告](../test/test-validation-report-20261228.md)
- [GitHub Actions文档](https://docs.github.com/en/actions)

### 9.3 故障排查清单

- [ ] 检查GitHub CLI是否安装和认证
- [ ] 确认工作流文件名正确
- [ ] 验证有最近的运行记录
- [ ] 检查网络连接到GitHub
- [ ] 确认仓库访问权限

---

**文档维护者**: Codex AI Agent  
**最后更新**: 2026-12-28  
**版本**: 1.0

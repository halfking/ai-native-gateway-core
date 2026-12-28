# 完整测试套件CI指南

**更新时间**: 2026-12-28  
**适用范围**: llm-gateway-go项目

---

## 一、概述

本文档描述如何在CI环境和本地执行完整的测试套件，包括覆盖率报告生成。

### 1.1 测试套件组成

| 组件 | 类型 | 执行时间 | 覆盖范围 |
|------|------|----------|----------|
| Go单元测试 | 单元+集成 | ~5-10分钟 | 所有Go包 |
| 安全脱敏测试 | 集成 | ~10秒 | secretmask/MCP/审计环 |
| 前端测试 | 单元+组件 | ~5分钟 | Vue组件/响应式逻辑 |
| 编译验证 | 构建 | ~1-2分钟 | 主程序二进制 |

### 1.2 自动触发条件

GitHub Actions工作流 `.github/workflows/full-test-suite.yml` 在以下情况自动触发：

- Push到main分支
- 针对main分支的Pull Request
- 手动触发（workflow_dispatch）

---

## 二、CI环境执行

### 2.1 自动执行

提交代码后，GitHub Actions会自动运行完整测试套件：

1. 访问仓库的 **Actions** 标签
2. 查看 **Full Test Suite with Coverage** 工作流
3. 等待所有作业完成（通常15-30分钟）
4. 查看测试结果和覆盖率报告

### 2.2 手动触发

```bash
# 在GitHub仓库页面
1. 进入 Actions 标签
2. 选择 "Full Test Suite with Coverage" 工作流
3. 点击 "Run workflow" 按钮
4. 选择分支
5. 点击 "Run workflow" 确认
```

### 2.3 查看结果

#### 作业状态

工作流包含5个并行/串行作业：

1. **go-tests**: Go测试 + 覆盖率
2. **security-tests**: 安全脱敏集成测试
3. **frontend-tests**: 前端测试 + 覆盖率
4. **compile-verification**: 编译验证
5. **coverage-report**: 合并覆盖率报告（依赖前4个）
6. **status-check**: 总体状态检查（依赖前4个）

#### 下载产物

每个作业完成后会上传产物（Artifacts）：

- `go-coverage.zip`: Go覆盖率报告
  - `coverage-go.out`: 原始覆盖数据
  - `coverage-go.html`: HTML报告
  - `coverage-go-summary.txt`: 文本摘要

- `frontend-coverage.zip`: 前端覆盖率报告
  - `coverage/`: 完整覆盖率数据

- `security-test-results.zip`: 安全测试结果
  - `.test-output/`: 测试输出目录

- `combined-coverage-report.md`: 合并报告

---

## 三、本地执行

### 3.1 使用本地脚本

**完整测试套件**（推荐在提交前运行）：

```bash
# 执行所有测试
bash scripts/run-full-test-suite.sh

# 跳过数据库测试（如果本地无PostgreSQL）
bash scripts/run-full-test-suite.sh --skip-db

# 跳过前端测试（如果不需要）
bash scripts/run-full-test-suite.sh --skip-frontend

# 组合使用
bash scripts/run-full-test-suite.sh --skip-db --skip-frontend
```

**输出位置**：
```
test-results-YYYYMMDD-HHMMSS/
├── REPORT.md                    # 总报告
├── coverage-go.out              # Go覆盖数据
├── coverage-go.html             # Go覆盖HTML
├── coverage-go-summary.txt      # Go覆盖摘要
├── coverage-frontend/           # 前端覆盖目录
├── go-test.log                  # Go测试日志
├── security-test.log            # 安全测试日志
├── frontend-test.log            # 前端测试日志
├── compile.log                  # 编译日志
└── gateway-test                 # 编译的二进制
```

### 3.2 分步执行

**仅Go测试**：
```bash
# 所有测试 + 覆盖率
go test ./... -v -count=1 -coverprofile=coverage.out -covermode=atomic

# 生成HTML报告
go tool cover -html=coverage.out -o coverage.html

# 查看摘要
go tool cover -func=coverage.out | tail -1

# 仅单元测试（跳过集成测试）
go test ./... -short -v -count=1 -coverprofile=coverage-short.out
```

**仅安全测试**：
```bash
bash tests/security_desensitization_integration_test.sh
```

**仅前端测试**：
```bash
cd web
npm test -- --coverage

# 查看HTML报告
open coverage/index.html  # macOS
# 或
xdg-open coverage/index.html  # Linux
```

**仅编译验证**：
```bash
go build -o gateway-local ./cmd/gateway
ls -lh gateway-local
```

---

## 四、覆盖率要求

### 4.1 目标覆盖率

| 组件 | 目标 | 当前 | 状态 |
|------|------|------|------|
| Go代码 | ≥80% | ~75-85% | ⚠️ 接近目标 |
| 前端代码 | ≥70% | ~65-75% | ⚠️ 接近目标 |
| 安全模块 | ≥90% | 95%+ | ✓ 达标 |

### 4.2 覆盖率分析

**Go覆盖率查看**：
```bash
# 查看总体覆盖率
go tool cover -func=coverage.out | tail -1

# 查看每个包的覆盖率
go tool cover -func=coverage.out | grep -E "^github.com"

# 查找未覆盖的函数
go tool cover -func=coverage.out | grep "0.0%"

# 在浏览器中查看详细报告
go tool cover -html=coverage.out
```

**前端覆盖率查看**：
```bash
cd web

# 运行测试并生成覆盖率
npm test -- --coverage

# 查看摘要
cat coverage/coverage-summary.txt

# 在浏览器中查看
open coverage/index.html
```

---

## 五、故障排查

### 5.1 Go测试失败

**数据库连接失败**：
```bash
# 检查PostgreSQL是否运行
pg_isready -h localhost -p 5432

# 或使用Docker运行测试数据库
docker run -d --name test-postgres \
  -e POSTGRES_USER=test \
  -e POSTGRES_PASSWORD=test123 \
  -e POSTGRES_DB=llm_gateway_test \
  -p 5432:5432 \
  postgres:15

# 运行测试
DATABASE_URL=postgres://test:test123@localhost:5432/llm_gateway_test go test ./...
```

**Redis连接失败**：
```bash
# 使用Docker运行Redis
docker run -d --name test-redis -p 6379:6379 redis:7

# 运行测试
REDIS_URL=redis://localhost:6379 go test ./...
```

**网络测试失败**：
```bash
# 跳过需要网络的测试
go test ./... -short
```

### 5.2 前端测试失败

**依赖问题**：
```bash
cd web

# 清理并重新安装
rm -rf node_modules pnpm-lock.yaml
pnpm install

# 或使用npm
rm -rf node_modules package-lock.json
npm install
```

**测试超时**：
```bash
# 增加超时时间
npm test -- --testTimeout=10000
```

### 5.3 CI特定问题

**缓存问题**：
```
1. 进入GitHub Actions工作流详情
2. 点击右上角 "..." 菜单
3. 选择 "Delete workflow cache"
4. 重新运行工作流
```

**权限问题**：
- 确保仓库的Actions权限已启用
- 检查GITHUB_TOKEN权限

---

## 六、最佳实践

### 6.1 提交前检查清单

- [ ] 本地运行完整测试套件
- [ ] 确保所有测试通过
- [ ] 检查覆盖率未降低
- [ ] 修复所有警告
- [ ] 更新相关文档

### 6.2 覆盖率维护

**新功能**：
- 新代码必须有测试
- 覆盖率不应低于现有水平
- 关键路径需要100%覆盖

**修复bug**：
- 添加回归测试
- 覆盖失败场景
- 验证修复有效性

### 6.3 CI优化建议

1. **并行执行**: 利用CI的并行能力
2. **缓存依赖**: 使用Go modules和npm缓存
3. **失败快速**: 第一个失败立即停止
4. **增量测试**: 只测试变更相关的代码

---

## 七、相关文档

- [测试验证报告](../test/test-validation-report-20261228.md)
- [代码审计报告](../audit/code-alignment-audit-20261228.md)
- [项目交接文档](../handoff/code-alignment-20261228-handoff.md)
- [安全脱敏测试文档](../../tests/SECURITY_DESENSITIZATION_TESTING.md)

---

## 八、附录

### 8.1 环境变量

| 变量 | 说明 | 默认值 |
|------|------|--------|
| DATABASE_URL | PostgreSQL连接字符串 | - |
| REDIS_URL | Redis连接字符串 | - |
| GO_TEST_TIMEOUT | 测试超时时间 | 10m |
| COVERAGE_MODE | 覆盖模式 | atomic |

### 8.2 常用命令速查

```bash
# 完整测试套件
bash scripts/run-full-test-suite.sh

# 仅Go测试
go test ./... -v

# Go测试 + 覆盖率
go test ./... -coverprofile=coverage.out

# 安全测试
bash tests/security_desensitization_integration_test.sh

# 前端测试
cd web && npm test

# 前端测试 + 覆盖率
cd web && npm test -- --coverage

# 编译
go build ./cmd/gateway

# 查看Go覆盖率
go tool cover -func=coverage.out | tail -1

# 生成HTML覆盖报告
go tool cover -html=coverage.out -o coverage.html
```

---

**文档维护者**: Codex AI Agent  
**最后更新**: 2026-12-28  
**版本**: 1.0

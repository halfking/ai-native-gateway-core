# Installer 测试套件

本目录包含 LLM Gateway 安装器的自动化测试脚本。

## 测试脚本

### test-lite-install.ps1

测试 lite 模式的完整安装/更新/卸载流程。

**测试场景**：
- 场景 0：编译 installer
- 场景 A：Lite 模式全新安装
- 场景 B：Lite 模式更新安装（保留配置）
- 场景 C：卸载（保留数据）
- 场景 D：卸载（彻底清理）

**前置条件**：
- Windows 环境
- Docker Desktop 已安装并运行
- Go 1.21+ 已安装（用于编译）
- 管理员权限（Docker 操作需要）

**使用方法**：
```powershell
# 在 PowerShell 中执行
cd tests/installer
.\test-lite-install.ps1
```

**预期输出**：
```
========================================
LLM Gateway Lite 模式安装测试套件
========================================

━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
▶ 场景 0：编译 installer
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
编译 installer...
✅ PASS: installer 二进制已生成

━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
▶ 场景 A：Lite 模式全新安装
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
执行 lite 模式安装...
✅ PASS: 配置文件已生成
✅ PASS: Docker Compose 文件已生成
✅ PASS: .env 包含正确的 STORAGE_MODE
✅ PASS: Gateway 容器正在运行
✅ PASS: Citus 容器未运行（lite 模式）
✅ PASS: Redis 容器未运行（lite 模式）
✅ PASS: compose.yml 不包含 citus 服务
✅ PASS: 健康检查端点返回 200

━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
▶ 场景 B：Lite 模式更新安装（保留配置）
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
添加自定义配置: TEST_CUSTOM_KEY=preserve-this-value-123
执行更新安装...
✅ PASS: 自定义配置已保留
✅ PASS: Gateway 容器仍在运行

━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
▶ 场景 C：卸载（保留数据）
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
执行卸载（保留数据）...
✅ PASS: Gateway 容器已停止
✅ PASS: .env 文件已保留
✅ PASS: 附件数据已保留

━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
▶ 场景 D：卸载（彻底清理）
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
重新安装以测试 --purge...
执行卸载（彻底清理）...
✅ PASS: Gateway 容器已停止
✅ PASS: .env 文件已删除
✅ PASS: db/data 目录已删除
✅ PASS: redis/data 目录已删除
✅ PASS: attachments 目录已删除

========================================
✅ 所有测试通过！
========================================
```

## 手动测试

如果需要手动测试，可以按照以下步骤：

### 1. 编译 installer

```powershell
cd installer
go build -o bin/llm-gw-installer.exe ./cmd/llm-gw-installer/
```

### 2. 测试 lite 模式安装

```powershell
# 创建测试目录
mkdir C:\temp\test-lite
cd C:\temp\test-lite

# 执行安装
C:\path\to\llm-gw-installer.exe install --mode lite --skip-prompt --dir .

# 验证
docker ps                           # 应只看到 kx-llm-gateway-go
cat .env | Select-String "STORAGE_MODE"  # 应为 lite
curl http://localhost:8781/healthz  # 应返回 200
```

### 3. 测试卸载（保留数据）

```powershell
C:\path\to\llm-gw-installer.exe uninstall
# 验证 .env 和数据目录仍存在
```

### 4. 测试卸载（彻底清理）

```powershell
# 重新安装
C:\path\to\llm-gw-installer.exe install --mode lite --skip-prompt --dir .

# 彻底卸载
C:\path\to\llm-gw-installer.exe uninstall --purge

# 验证 .env 和数据目录已删除
```

## 已知限制

1. **Maestro 不适用**：Maestro 是移动端 UI 自动化工具，不适合 CLI 安装器测试
2. **Windows 环境**：当前测试脚本仅支持 Windows（PowerShell）
3. **Docker 依赖**：测试需要 Docker Desktop 运行

## 未来改进

- [ ] 添加 Linux/macOS 对应的 Bash 测试脚本
- [ ] 添加 Full 模式测试
- [ ] 添加镜像 fallback 链测试
- [ ] 添加网络隔离环境测试
- [ ] 集成到 CI/CD 流程

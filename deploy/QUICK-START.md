# LLM Gateway 快速开始指南

**目标**：5 分钟内完成首次部署

---

## 🎯 选择您的场景

### 场景 1：开发者本地测试（最快）

**耗时**：3 分钟  
**目标**：快速搭建开发环境

```bash
# 1. 确保 Docker 运行中
docker info

# 2. 进入部署目录
cd deploy

# 3. 执行 Lite 模式安装
bash scripts/install/install.sh --mode lite --skip-prompt

# 4. 验证安装
curl http://localhost:8781/healthz
# 应返回：{"status":"healthy"}
```

**就是这样！** Gateway 已运行在 http://localhost:8781

---

### 场景 2：生产环境首次部署

**耗时**：10 分钟  
**目标**：在新服务器上部署完整系统

```bash
# 1. SSH 到目标服务器
ssh root@your-server

# 2. 克隆仓库
git clone https://github.com/your-org/llm-gateway-go.git
cd llm-gateway-go

# 3. 进入部署目录
cd deploy

# 4. 执行 Full 模式安装
bash scripts/install/install.sh --mode full --skip-prompt

# 5. 验证安装
curl http://localhost:8781/healthz
```

**完成！** 系统已启动，数据库已初始化

---

### 场景 3：生产环境升级（无停机）

**耗时**：5-10 分钟  
**目标**：零停机升级到新版本

```bash
# 在本地仓库执行
cd deploy
bash scripts/production/deploy-245.sh --seq 3240

# 自动流程：
#   编译 → 上传 → 启动候选 → 健康检查 → 蓝绿切换 → 验证
#   停机窗口：仅 5-8 秒

# 验证部署
curl https://llmgo.kxpms.cn/api/system/version | jq .
```

**完成！** 新版本已上线，旧版本可随时回滚

---

## 🚨 遇到问题？

### Docker 未运行

```bash
# Windows: 启动 Docker Desktop
# Linux: sudo systemctl start docker
```

### 端口被占用

```bash
# 停止旧容器
docker stop $(docker ps -q --filter "name=llm-gateway")

# 重新安装
bash scripts/install/install.sh --mode lite --skip-prompt
```

### 需要更多帮助

查看完整文档：[README.md](README.md)

---

## 📋 检查清单

### 全新安装前

- [ ] Docker Desktop 已安装并运行
- [ ] 磁盘空间 >5GB（Lite）/ >20GB（Full）
- [ ] 网络连接正常
- [ ] 旧容器已停止（如适用）

### 生产升级前

- [ ] SSH 访问目标服务器
- [ ] 旧版本已 verified=true
- [ ] DB 迁移脚本已检查
- [ ] 回滚计划已准备

---

## 🎓 下一步

**新手**：
1. ✅ 完成快速开始（本文档）
2. 📖 阅读 [README.md](README.md)（完整指南）
3. 🔧 查看 [docs/05-troubleshooting.md](docs/05-troubleshooting.md)（故障排查）

**进阶**：
1. 📊 理解蓝绿部署：[docs/03-blue-green-deployment.md](docs/03-blue-green-deployment.md)
2. ⏪ 学习回滚操作：[docs/04-rollback.md](docs/04-rollback.md)
3. 🛠️ 日常维护：[docs/06-maintenance.md](docs/06-maintenance.md)

---

**最后更新**：2026-12-05

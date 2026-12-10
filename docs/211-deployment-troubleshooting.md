# 211 蓝绿部署故障排除指南

## 问题：当前主槽未就绪，拒绝常规蓝绿发布

### 错误原因

这个错误是**安全守卫**，在部署前检查当前活跃槽是否健康。检查失败的可能原因：

1. **容器停止或崩溃** - 活跃槽的容器未运行
2. **应用未就绪** - 容器运行但应用启动未完成或遇到错误
3. **健康检查超时** - 应用响应缓慢或资源不足
4. **配置异常** - nginx upstream 配置被手工修改

### 立即解决方案

#### 方案 1: 自动诊断和修复（推荐）

```bash
# 1. 诊断当前状态
bash scripts/diagnose-211-slot-status.sh

# 2. 如果诊断发现容器停止，自动修复
bash scripts/fix-211-slot-health.sh --auto

# 3. 修复完成后重新部署
bash scripts/deploy-211.sh
```

#### 方案 2: 手工检查和修复

```bash
# 1. 检查容器状态
ssh 211 'docker ps -a | grep llm-gateway-211'

# 2a. 如果容器停止，启动它
ssh 211 'docker start llm-gateway-211-a'  # 或 llm-gateway-211-b

# 2b. 如果容器损坏，重启它
ssh 211 'docker restart llm-gateway-211-a'

# 3. 等待容器就绪（通常需要 30-60 秒）
# 检查健康端点
ssh 211 'curl -s http://127.0.0.1:8781/readyz | python3 -m json.tool'

# 4. 确认就绪后重新部署
bash scripts/deploy-211.sh
```

#### 方案 3: 使用回滚恢复

如果活跃槽的镜像损坏或配置错误：

```bash
# 回滚到活跃槽（使用已保留的镜像）
bash scripts/deploy-211.sh --rollback a   # 或 --rollback b
```

### 预防措施

#### 1. 添加监控告警

在 211 机器上设置 cron job 监控容器健康：

```bash
# 编辑 crontab
ssh 211 'crontab -e'

# 添加以下行（每分钟检查一次）
* * * * * docker ps | grep -q 'llm-gateway-211-[ab].*Up' || echo "LLM Gateway container down at $(date)" | mail -s "211 Gateway Alert" your@email.com
```

#### 2. 配置容器自动重启

确保容器有自动重启策略：

```bash
# 检查重启策略
ssh 211 'docker inspect llm-gateway-211-a --format "{{.HostConfig.RestartPolicy.Name}}"'

# 如果不是 "unless-stopped"，更新它
# 注意：这需要在下次部署时通过 docker run 参数设置
```

#### 3. 增加健康检查超时

如果应用启动时间较长，可以调整探针超时：

```bash
# 在部署时设置更长的超时（默认 240 秒）
PROBE_TIMEOUT_SECS=360 bash scripts/deploy-211.sh
```

#### 4. 定期检查资源使用

```bash
# 检查 211 的资源使用情况
ssh 211 'docker stats --no-stream'

# 检查磁盘空间
ssh 211 'df -h'

# 检查内存
ssh 211 'free -h'
```

### 常见场景和解决方法

#### 场景 1: "今天刚好一会，现在又出问题"（间歇性故障）

**可能原因：**
- 容器被 OOM killer 杀死（内存不足）
- 依赖服务（PG/Redis）间歇性不可用
- 网络抖动导致健康检查超时

**解决方法：**
```bash
# 1. 检查容器日志中的 OOM 信息
ssh 211 'dmesg -T | grep -i oom'

# 2. 检查容器退出原因
ssh 211 'docker inspect llm-gateway-211-a --format "{{.State.ExitCode}}"'
# 退出码 137 = OOM killed

# 3. 增加容器内存限制（在下次部署时）
# 或者优化应用内存使用

# 4. 临时修复：重启容器
bash scripts/fix-211-slot-health.sh --auto
```

#### 场景 2: 容器正在运行但健康检查失败

**可能原因：**
- 应用仍在启动（ensure 链未完成）
- 数据库连接问题
- 配置错误

**解决方法：**
```bash
# 1. 查看应用日志
ssh 211 'docker logs --tail 100 llm-gateway-211-a | grep -i error'

# 2. 检查数据库连接
ssh 211 'docker exec llm-gateway-211-a psql -h acc-pg17 -U llm_gateway -d llm_gateway -c "SELECT 1"'

# 3. 检查 Redis 连接
ssh 211 'docker exec llm-gateway-211-a redis-cli -h memora-redis -p 6379 PING'

# 4. 如果是启动缓慢，等待更长时间
# 通常 2-5 分钟内应该就绪
```

#### 场景 3: nginx upstream 配置异常

**可能原因：**
- 手工修改了配置文件
- 配置文件被意外覆盖

**解决方法：**
```bash
# 1. 检查配置
ssh 211 'grep -A 10 "upstream ns_llm_gateway_upstream" /etc/nginx/conf.d/ns-gateway-211.conf'

# 2. 确认端口正确（应该是 8781 或 8783）
# 如果端口错误，使用 --rollback 修复
bash scripts/deploy-211.sh --rollback a   # 或 b
```

### 新的错误信息

修改后的部署脚本现在会提供详细的错误信息，包括：

1. **具体的失败步骤**（nginx 配置读取 / 端口验证 / 健康检查）
2. **当前的槽位状态**（哪个槽是活跃的，端口是什么）
3. **诊断命令**（如何查看日志和状态）
4. **修复建议**（启动容器 / 重启 / 回滚）

### 工具脚本

| 脚本 | 用途 | 命令 |
|------|------|------|
| 诊断脚本 | 检查槽位状态和健康 | `bash scripts/diagnose-211-slot-status.sh` |
| 修复脚本 | 自动修复健康问题 | `bash scripts/fix-211-slot-health.sh --auto` |
| 体检脚本 | 只读检查（不修改） | `bash scripts/deploy-211.sh --doctor` |

### 紧急联系清单

如果以上方法都无效：

1. **查看完整日志**
   ```bash
   ssh 211 'docker logs llm-gateway-211-a > /tmp/gateway-logs.txt'
   scp 211:/tmp/gateway-logs.txt .
   ```

2. **检查系统资源**
   ```bash
   ssh 211 'top -b -n 1 | head -20'
   ssh 211 'docker system df'
   ```

3. **强制重建（最后手段）**
   ```bash
   # 这会导致短暂的服务中断
   ssh 211 'docker stop llm-gateway-211-a llm-gateway-211-b'
   bash scripts/deploy-211.sh
   ```

### 相关文档

- 部署脚本文档：`scripts/deploy-211.sh` 文件头部注释
- 蓝绿部署引擎：`scripts/deploy-seamless-docker.sh`
- AGENTS.md：历史部署记录和已知问题

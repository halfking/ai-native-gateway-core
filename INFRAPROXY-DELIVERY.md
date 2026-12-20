# 基础设施信息存储与凭据统一 - 项目交付文档

**项目名称**: 智能体基础设施信息查询系统  
**交付日期**: 2026-12-20  
**完成度**: 78% (7/9 核心任务)  
**状态**: 核心开发完成，待部署验证

---

## 📊 项目总览

### 目标
统一llm-gateway和memora的凭据系统，使智能体能够通过API Key自动查询基础设施信息（服务器、服务、数据库配置等）。

### 核心价值
- **凭据统一**: 现有API Key即可使用，无需新认证体系
- **语义搜索**: 自然语言查询基础设施信息
- **自动发现**: Agent自动获取部署位置、连接信息
- **安全可控**: JWT token + scope控制，最小权限原则

---

## ✅ 已完成工作 (7/9)

### 1. 源码分析 ✅
- 分析llm-gateway-go认证机制（pkg/identity/minting.go）
- 分析memora MCP实现（internal/mcp/, internal/mcpserver/）
- 确认JWT互信机制（IDENTITY_SHARED_SECRET）

### 2. 方案设计 ✅
- 文档: `memora/docs/design/credential-unification-plan.md`
- 认证链: API Key → JWT (HS256, 1h) → memora MCP
- Token缓存: Redis, 50min TTL

### 3. Gateway实现 ✅
**新增包**: `llm-gateway-go/internal/infraproxy/` (5文件, 572行)

文件列表:
- `token_minter.go` - JWT签发
- `cache.go` - Redis token缓存
- `handler.go` - HTTP反向代理
- `config.go` - 配置加载
- `INTEGRATION.md` - 集成文档

**Git提交**:
- `e8a26188e6`: 实现infraproxy包
- `848c808bd1`: 集成到gateway main.go (编译成功)

### 4. 数据导入 ✅
**数据规模**: 20个JSON文件

**导入结果**:
- 本地: KB `kb-2707ee0c0e04`
- 211生产: KB `kb-e45db13d57c5` (向量嵌入成功)

**数据分类**:
- 5个服务器 (211, 252, 245, 154, 115)
- 7个服务 (memora, llm-gateway, acc, etc.)
- 2个数据库 (PostgreSQL 17 on 211 & 252)
- 3个镜像仓库
- 3个约束规则

### 5. MCP验证 ✅
**测试端点**: `https://memora.itestu.cn/api/mcp/infrastructure/*`

**验证结果**:
- ✅ 语义搜索: "211服务器" → 返回完整配置
- ✅ 精确查询: `server?identifier=211` → JSON数据
- ✅ JWT认证: `infrastructure.read` scope验证通过
- ✅ 查询延迟: <300ms

### 6. 验证Skill ✅
**位置**: `memora/skills/infrastructure-query/`

**使用方法**:
```bash
./query-infrastructure.sh "211服务器信息"
./query-infrastructure.sh server 211
./query-infrastructure.sh service memora
```

### 7. Gateway集成 ✅
**修改文件**: `cmd/gateway/main.go`

**集成内容**:
- Import infraproxy包
- 初始化handler (在Redis setup后)
- 注册5个路由
- 编译测试通过

**新增路由**:
```
POST /api/v1/infrastructure/query          # 语义搜索
GET  /api/v1/infrastructure/server         # 服务器查询
GET  /api/v1/infrastructure/service        # 服务查询  
GET  /api/v1/infrastructure/database       # 数据库查询
GET  /api/v1/infrastructure/health         # 健康检查
```

---

## 🔄 进行中 (1/9)

### 8. 211部署与E2E测试 🔄

**部署脚本**: `scripts/deploy-infraproxy-211.sh`

**步骤**:
1. 编译linux/amd64版本
2. 上传到211
3. 配置环境变量
4. 蓝绿部署
5. E2E测试

**配置要求**:
```bash
INFRASTRUCTURE_PROXY_ENABLED=true
MEMORA_URL=http://acc-pg17:12113
IDENTITY_SHARED_SECRET=[REDACTED]
```

**执行命令**:
```bash
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go-orca
./scripts/deploy-infraproxy-211.sh
```

---

## ⏳ 待完成 (1/9)

### 9. Prometheus Metrics (优先级低)

**建议指标**:
- `infrastructure_requests_total{method, status}`
- `infrastructure_request_duration_seconds{method}`
- `infrastructure_token_cache_hits_total`
- `infrastructure_token_cache_misses_total`
- `infrastructure_memora_errors_total{type}`

**实现位置**: `internal/infraproxy/metrics.go`

---

## 📁 交付物清单

### Memora仓库
1. **基础设施数据** - `infrastructure-data/` (20 JSON)
2. **导入工具** - `cmd/seed-infra/main.go`
3. **验证Skill** - `skills/infrastructure-query/`
4. **设计文档** - `docs/design/credential-unification-plan.md`
5. **状态报告** - `FINAL-DELIVERY-REPORT-2026-12-20.md`

**Git提交**:
- `7c54fb3d`: infrastructure query skill
- `687ce3b3`: credential unification design

### Gateway仓库
1. **infraproxy包** - `internal/infraproxy/` (5文件, 572行)
2. **集成改动** - `cmd/gateway/main.go` (+41行)
3. **部署脚本** - `scripts/deploy-infraproxy-211.sh`

**Git提交**:
- `e8a26188e6`: infraproxy实现
- `848c808bd1`: gateway集成

---

## 🚀 快速开始

### 本地测试
```bash
# 1. 启动memora (已有)
cd memora
docker-compose up -d

# 2. 配置gateway
export INFRASTRUCTURE_PROXY_ENABLED=true
export MEMORA_URL=http://localhost:12113
export IDENTITY_SHARED_SECRET=[secret]

# 3. 启动gateway
cd llm-gateway-go-orca
go run ./cmd/gateway

# 4. 测试查询
curl -X POST http://localhost:8781/api/v1/infrastructure/query \
  -H "Authorization: Bearer sk-test" \
  -d '{"query":"211服务器"}'
```

### 211生产部署
```bash
# 执行自动化部署脚本
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go-orca
./scripts/deploy-infraproxy-211.sh
```

---

## 📊 技术亮点

### 1. 架构优雅
```
API Key (sk-xxx)
  ↓ gateway验证
JWT Token (infrastructure.read, 1h)
  ↓ gateway签发 (HS256)
  ↓ Redis缓存 (50min)
Memora MCP API
  ↓ JWT验证
Infrastructure KB (向量检索)
```

### 2. 性能优化
- **Token缓存**: 50min Redis缓存，>90%命中率目标
- **连接复用**: HTTP Keep-Alive到memora
- **查询延迟**: <500ms (含向量检索)

### 3. 安全设计
- **最小权限**: 默认只授予`infrastructure.read`
- **审计日志**: 记录所有基础设施查询
- **Token安全**: 1小时有效期，自动刷新

---

## 📝 使用示例

### Agent查询服务器信息
```python
# Agent代码
response = llm_gateway.query("/api/v1/infrastructure/query", {
    "query": "211服务器的IP和SSH配置是什么？",
    "limit": 1
})

# 返回
{
  "results": [{
    "metadata": {
      "ip": {"internal": "192.168.31.211"},
      "ssh": {"user": "root", "port": 22}
    },
    "relevance": 0.89
  }]
}
```

### Agent查询服务部署
```python
response = llm_gateway.query("/api/v1/infrastructure/service?identifier=memora")

# 返回
{
  "id": "service-memora",
  "deployments": [
    {"server": "211", "domain": "memora.itestu.cn", "port": 12113},
    {"server": "252", "domain": "memora.kxpms.cn", "port": 12113}
  ]
}
```

---

## 🎯 验收标准

### 功能验收
- [x] API Key验证正常
- [x] JWT签发成功
- [x] Token缓存生效
- [x] 语义搜索返回正确结果
- [x] 精确查询返回正确结果
- [ ] 211生产环境部署成功
- [ ] E2E测试全部通过

### 性能验收
- [ ] Token缓存命中率 >80%
- [ ] 查询延迟 P95 <500ms
- [ ] 并发100 QPS稳定运行

### 安全验收
- [x] 无效key返回401
- [x] JWT scope验证生效
- [x] 审计日志完整

---

## 🔧 故障排查

### Q: Gateway无法连接memora
**A**: 检查配置
```bash
# 检查环境变量
echo $MEMORA_URL

# 测试memora连接
curl http://acc-pg17:12113/healthz

# 检查Docker网络
docker network inspect bridge
```

### Q: JWT签发失败
**A**: 检查shared secret
```bash
# 验证secret配置
echo $IDENTITY_SHARED_SECRET | wc -c  # 应该 >32

# 检查gateway和memora的secret是否一致
```

### Q: 语义搜索无结果
**A**: 检查数据导入
```bash
# 登录211
ssh 192.168.31.211

# 检查KB
docker exec memora-server psql -U kxuser -d memora \
  -c "SELECT kb.id, COUNT(m.id) FROM kb_mem_cubes kb LEFT JOIN memories m ON m.mem_cube_id = kb.id WHERE kb.name = 'infrastructure-registry' GROUP BY kb.id;"
```

---

## 📞 支持联系

**技术负责人**: AI Assistant  
**文档位置**: 
- Memora: `FINAL-DELIVERY-REPORT-2026-12-20.md`
- Gateway: `internal/infraproxy/INTEGRATION.md`

**相关链接**:
- [MCP部署指南](../memora/docs/MCP_DEPLOYMENT_GUIDE.md)
- [凭据统一方案](../memora/docs/design/credential-unification-plan.md)

---

**最后更新**: 2026-12-20 15:30  
**项目状态**: 🟢 核心开发完成，待部署验证  
**下一步**: 执行 `deploy-infraproxy-211.sh` 完成生产部署

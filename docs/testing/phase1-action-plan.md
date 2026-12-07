# Phase 1 启动计划：Mock基础设施部署（2天）

**目标**: 建立完整的分布式Mock系统 + 监控栈 + 测试数据集  
**时间**: Day 1-2 (2×8小时)  
**目标完成**: 可运行的本地全栈 + 远程三层部署

---

## Day 1: Mock系统 + 数据生成

### Part 1A: 本地Mock系统验证（上午2h）

```bash
# 1. 进入项目目录
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go

# 2. 启动本地Mock系统（60个实例）
bash scripts/start-60-mocks.sh

# 预期输出:
# [start-mocks]✓ 启动完成: 60 个新启动, 0 个已运行
# [start-mocks]✓ 健康检查: 60/60 个可用

# 3. 验证Mock编排器
python3 scripts/mock-orchestrator-v2.py health-matrix

# 预期输出:
# Group  Profile      Status
# ─────  ────────────────────────  ─────────────
#   A    OpenAI-high-availability  ✓heal ✓heal ✓heal ✓heal ✓heal
#   B    Anthropic-balanced  ✓heal ✓heal ✓heal ✓heal ✓heal
#   ...（12个Group）

# 4. 测试动态故障注入
python3 scripts/mock-orchestrator-v2.py set-group A slow --ttl 30

# 预期: Group A切换为slow模式，30秒后自动恢复
```

**验收标准**:
- ✅ 60个Mock实例全部可用
- ✅ 编排器响应时间<100ms
- ✅ 故障注入即时生效

---

### Part 1B: 测试数据集生成（上午2h）

```bash
# 1. 验证生产数据访问
psql -h 192.168.31.211 -U llm_gateway_user -d production \
  -c "SELECT COUNT(*) FROM sessions WHERE created_at > NOW() - INTERVAL '7 days';"

# 预期: >1000条记录

# 2. 导出匿名化样本（1000条）
cat > /tmp/export-sessions.sql << 'SQL'
COPY (
  SELECT 
    id, 
    model, 
    anonymize_pii(messages) as messages,
    tokens_used,
    response_time_ms,
    created_at
  FROM sessions 
  WHERE created_at > NOW() - INTERVAL '7 days'
  ORDER BY RANDOM()
  LIMIT 1000
) TO STDOUT WITH CSV HEADER;
SQL

psql -h 192.168.31.211 -U llm_gateway_user -d production \
  -f /tmp/export-sessions.sql > /tmp/real_sessions.csv

# 3. 生成混合Demo数据集
python3 << 'PYTHON'
import csv
import json
import random
from pathlib import Path

# 读取真实样本
real_data = []
with open('/tmp/real_sessions.csv', 'r') as f:
    reader = csv.DictReader(f)
    for row in reader:
 real_data.append(json.loads(row['messages']))

# 生成混合数据集
def generate_demo_tasks(n_short=30, n_long=50, n_large=20):
    """短会话(1-10轮) + 长会话(10-50轮) + 大内容(>50轮)"""
    tasks = []
    
    # 短会话：采样并截断到3-5轮
    for _ in range(n_short):
        base = random.choice(real_data)[:random.randint(3, 5)]
        tasks.append({
            "type": "short",
     "content_length": len(json.dumps(base)),
     "rounds": len(base),
            "data": base
        })
    
    # 长会话：采样并截断到10-30轮
    for _ in range(n_long):
        base = random.choice(real_data)[:random.randint(10, 30)]
        tasks.append({
            "type": "long",
     "content_length": len(json.dumps(base)),
     "rounds": len(base),
     "data": base
 })
    
    # 大内容：采样全部内容（如果超过4K则裁剪）
    for _ in range(n_large):
 base = random.choice(real_data)
 json_str = json.dumps(base)
        if len(json_str) > 4096:
     base = base[:20]  # 裁剪到20轮
        tasks.append({
            "type": "large",
     "content_length": len(json.dumps(base)),
     "rounds": len(base),
            "data": base
        })
    
    return tasks

tasks = generate_demo_tasks()
with open('demo_tasks.jsonl', 'w') as f:
    for task in tasks:
        f.write(json.dumps(task) + '\n')

print(f"✅ 生成 {len(tasks)} 个Demo任务")
print(f"   短会话: {len([t for t in tasks if t['type']=='short'])}")
print(f"   长会话: {len([t for t in tasks if t['type']=='long'])}")
print(f"   大内容: {len([t for t in tasks if t['type']=='large'])}")
PYTHON

# 4. 生成10组调用方配置
python3 << 'PYTHON'
import json

callers = []
for i in range(10):
    caller = {
        "id": f"caller-{i:02d}",
        "api_key": f"sk-test-{i:032d}",  # 假数据
 "tenant_id": f"tenant-{i%3}",   # 3个租户
        "concurrency": 10 + i*5,         # 10-55并发
        "rate_limit_rpm": 100 + i*20,   # 100-280 RPM
        "models": ["gpt-4", "claude-3", "gemini-pro"],
        "tasks": f"demo_tasks_{i}.jsonl"
    }
    callers.append(caller)

with open('demo_callers.json', 'w') as f:
    json.dump(callers, f, indent=2)

print(f"✅ 生成 10 个Demo调用方配置")
PYTHON
```

**验收标准**:
- ✅ 1000条真实样本导出成功
- ✅ 生成100个Demo任务（30短+50长+20大）
- ✅ 生成10个调用方配置
- ✅ 所有JSON数据格式有效

---

### Part 1C: 监控系统部署（下午2h）

```bash
# 1. 创建Docker Compose配置
cat > docker-compose.monitoring.yml << 'YAML'
version: '3.8'
services:
  prometheus:
    image: prom/prometheus:v2.47.0
    ports: ["9090:9090"]
    volumes:
      - ./monitoring/prometheus.yml:/etc/prometheus/prometheus.yml
      - prometheus_data:/prometheus
    command:
      - '--config.file=/etc/prometheus/prometheus.yml'
      - '--storage.tsdb.path=/prometheus'
      - '--storage.tsdb.retention.time=15d'

  grafana:
    image: grafana/grafana:10.2.0
    ports: ["3000:3000"]
    environment:
      - GF_SECURITY_ADMIN_PASSWORD=admin
    volumes:
      - grafana_data:/var/lib/grafana
      - ./monitoring/grafana/dashboards:/etc/grafana/provisioning/dashboards
      - ./monitoring/grafana/datasources:/etc/grafana/provisioning/datasources

  node-exporter:
    image: prom/node-exporter:v1.6.1
    ports: ["9100:9100"]
    volumes:
      - /proc:/host/proc:ro
      - /sys:/host/sys:ro
      - /:/rootfs:ro
    command:
      - '--path.procfs=/host/proc'
      - '--path.rootfs=/rootfs'
      - '--collector.filesystem.mount-points-exclude=^/(sys|proc|dev|host|etc)($$|/)'

volumes:
  prometheus_data:
  grafana_data:
YAML

# 2. 创建Prometheus配置
mkdir -p monitoring
cat > monitoring/prometheus.yml << 'YAML'
global:
  scrape_interval: 15s
  evaluation_interval: 15s

scrape_configs:
  - job_name: 'gateway'
    static_configs:
      - targets: ['localhost:8782']

  - job_name: 'node'
    static_configs:
      - targets: ['localhost:9100']

  - job_name: 'mocks'
    static_configs:
      - targets: ['localhost:19090', 'localhost:19091', 'localhost:19092']  # 采样3个
YAML

# 3. 启动监控栈
docker-compose -f docker-compose.monitoring.yml up -d

# 4. 验证可用性
sleep 10
curl -s http://localhost:9090/-/healthy || echo "Prometheus启动中..."
curl -s http://localhost:3000/api/health || echo "Grafana启动中..."
```

**验收标准**:
- ✅ Prometheus启动成功，/metrics可访问
- ✅ Grafana启动成功，web界面可访问 (http://localhost:3000)
- ✅ node-exporter采集本地指标

---

## Day 2: 远程部署 + 本地验收

### Part 2A: 30节点部署（上午3h）

```bash
# 1. SSH连接30节点
ssh -i ~/.ssh/id_rsa user@192.168.31.30

# 2. 克隆项目
git clone https://github.com/kaixuan/llm-gateway-go.git
cd llm-gateway-go

# 3. 启动60个Mock实例
# 修改start-60-mocks.sh中的端口范围（避免与本地冲突）
sed -i 's/START_PORT=19080/START_PORT=20080/' scripts/start-60-mocks.sh

bash scripts/start-60-mocks.sh
# 预期: 60/60 可用

# 4. 验证Mock可达性
curl -s http://localhost:20080/healthz || echo "Mock服务器启动中..."

# 5. 返回本地，配置网关指向30节点的Mock
# 修改~/.env或配置文件中的Mock地址
export MOCK_UPSTREAM="http://192.168.31.30:20080"
```

**验收标准**:
- ✅ 30节点SSH连接成功
- ✅ 60个Mock实例启动成功
- ✅ 本地可访问 http://192.168.31.30:20080/healthz

---

### Part 2B: 32节点部署（上午1h）

```bash
# 1. SSH连接32节点
ssh -i ~/.ssh/id_rsa user@192.168.31.32

# 2. 安装k6
# macOS本地已安装，但需部署到32
curl https://rpm.nodesource.com/setup_lts.x | sudo bash
sudo yum install -y nodejs

# 或使用Docker
docker run --rm -v $(pwd):/scripts grafana/k6:latest run /scripts/k6-scripts/mixed-load-test.js

# 3. 配置调用方环境
export GATEWAY_URL="http://192.168.31.211:8782"
export ADMIN_API_KEY="sk-admin-xxx"  # 从211获取

# 4. 验证连接
curl -s -H "Authorization: Bearer $ADMIN_API_KEY" \
  $GATEWAY_URL/api/v1/health
```

**验收标准**:
- ✅ 32节点SSH连接成功
- ✅ k6可运行
- ✅ 能正常连接211网关

---

### Part 2C: 本地全栈验收（下午2h）

```bash
# 1. 启动本地网关（如未启动）
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go
make build && ./gateway &

# 2. 配置本地测试环境
export GATEWAY_URL="http://localhost:8782"
export MOCK_GROUP="A"
export NUM_CALLERS=5
export DURATION=300  # 5分钟

# 3. 运行混合负载测试
k6 run k6-scripts/mixed-load-test.js \
  -e GATEWAY_URL=$GATEWAY_URL \
  -e NUM_CLIENTS=50 \
  -e DURATION=${DURATION} \
  --out csv=test_results.csv

# 预期输出示例:
# ✓ auth_ok......................... 2500
# ✓ chat_success.................... 2400
# ✗ chat_timeout (timeout).......... 50
#
# Check failureRate................ ✓ 2% < 5%
# duration......................... ✓ 300.5s
# dropped_requests................ 0
# dropped_websocket_frames......... 0
# http_req_blocked................. 50ms
# http_req_connecting............. 10ms
# http_req_duration............... 250ms
# http_req_failed.................. 2%
# http_req_receiving.............. 20ms
# http_req_sending................ 5ms
# http_req_tls_handshaking........ 0ms
# http_req_waiting................ 225ms
# iteration_duration.............. 1.2s
# iterations....................... 2500
# vus............................. 50
# vus_max......................... 50

# 4. 检查监控数据
curl -s 'http://localhost:9090/api/v1/query?query=gateway_request_total' | jq '.data.result[0]'

# 5. 访问Grafana仪表板
echo "访问 http://localhost:3000 (admin/admin)"
```

**验收标准**:
- ✅ 网关启动成功
- ✅ k6压力测试运行完成
- ✅ 失败率<5%
- ✅ P95延迟<2秒
- ✅ Prometheus采集数据>1000条
- ✅ Grafana可视化生效

---

## 交付物检查清单

### Part 1 (本地开发)
- [ ] 60个Mock实例本地可用
- [ ] mock-orchestrator-v2.py正常响应
- [ ] demo_tasks.jsonl (100个任务)
- [ ] demo_callers.json (10个调用方)
- [ ] docker-compose.monitoring.yml 启动成功
- [ ] Prometheus采集指标正常
- [ ] Grafana仪表板可访问

### Part 2 (远程部署)
- [ ] 30节点: 60个Mock实例@20080-20139
- [ ] 32节点: k6可运行，能连接211网关
- [ ] 本地可访问30节点Mock系统
- [ ] 本地全栈测试通过

### 文档交付
- [ ] phase0-audit-report.md ✅ (已生成)
- [ ] phase1-action-plan.md ✅ (本文档)
- [ ] phase1-completion-report.md (待生成)

---

## 风险与应急预案

| 风险 | 征兆 | 应急方案 |
|-----|------|---------|
| Mock启动失败 | /healthz返回502 | 检查端口冲突，清理/tmp/mock-*.pid |
| 数据导出超时 | psql命令卡住 | 检查211DB连接，使用较小LIMIT |
| Docker启动失败 | "Cannot connect to Docker daemon" | 检查Docker daemon，或改用二进制部署 |
| 30节点SSH超时 | Connection timeout | 检查防火墙，确认IP正确 |

---

## 下一步：Phase 2 (Day 3-4)

**输入**: Phase 1完成的Mock系统 + 数据集  
**输出**: L0-L3分层测试结果  
**执行**: 4个子代理并行执行

---

**生成人**: 龙王  
**生成时间**: 2026-12-07 21:35  
**参考**: Phase 0审计报告 + 现有Mock系统源代码

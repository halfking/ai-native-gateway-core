# Phase 1 剩余工作执行指南

**状态**: ⚠️ 核心测试未完成（30/32分布式部署）  
**优先级**: 🔴 P0（需求核心诉求）  
**预计时间**: 2-3小时  
**执行者**: 需要SSH权限的操作员

---

## 一、当前完成情况

### ✅ 已完成（本地验证）
- L0功能点测试（18/19场景，94.7%）
- L1流程测试（E2E路径）
- L2压力测试（本地19场景）
- L3性能曲线（4并发级别）
- L4-L7（故障/安全/修复/报告）

**限制**：所有测试基于**本地tests/stress harness**（4个Mock，单机环境）

---

### ❌ 未完成（需求核心）

| 项目 | 需求要求 | 当前状态 | 阻塞原因 |
|------|---------|---------|---------|
| **Demo供应商部署** | 192.168.31.30，20个供应商，不同故障率 | ❌ 未部署 | SSH权限 |
| **Demo调用方部署** | 192.168.31.32，32个Agent实例 | ❌ 未部署 | SSH权限 |
| **Demo数据集** | 真实会话（短/长/大内容） | ❌ 未生成 | 211认证障碍 |
| **三机并发压测** | 211网关 + 30供应商 + 32调用方 | ❌ 未执行 | 前置未完成 |
| **监控栈部署** | Prometheus + Grafana + node-exporter | ❌ 未部署 | 时间不足 |
| **log跟踪方案** | CPU/内存/磁盘/网络监测 | ⏳ 已规划 | 未实施 |

---

## 二、补充执行方案（分步骤）

### Step 1: 配置SSH免密登录（5分钟）

```bash
# 在本机（192.168.31.32）执行

# 1. 检查是否已有密钥
ls -la ~/.ssh/id_* 

# 2. 如无密钥，生成新密钥
ssh-keygen -t ed25519 -C "test-deployment"

# 3. 复制公钥到30/32（需要密码）
ssh-copy-id root@192.168.31.30
ssh-copy-id root@192.168.31.32

# 4. 验证免密登录
ssh root@192.168.31.30 "hostname"
ssh root@192.168.31.32 "hostname"
```

**预期输出**：
```
root@192.168.31.30's password: [输入密码]
<hostname>

root@192.168.31.32's password: [输入密码]
<hostname>
```

---

### Step 2: 部署20个Mock供应商到30节点（15分钟）

```bash
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go

# 1. 同步Mock代码到30
scp scripts/mocks/llm-mock-upstream/server-v2.py root@192.168.31.30:/opt/llm-mocks/
scp scripts/mock-orchestrator-v2.py root@192.168.31.30:/opt/llm-mocks/

# 2. 在30节点安装Python依赖
ssh root@192.168.31.30 << 'EOF'
python3 -m pip install aiohttp --break-system-packages || \
python3 -m venv /opt/llm-mocks/venv && \
source /opt/llm-mocks/venv/bin/activate && \
pip install aiohttp
EOF

# 3. 启动20个Mock实例（端口19000-19019）
ssh root@192.168.31.30 << 'EOF'
set -e
cd /opt/llm-mocks

# 激活venv（如果用了虚拟环境）
source venv/bin/activate 2>/dev/null || true

# 停止已有实例
pkill -f "server-v2.py" || true
sleep 2

# 启动20个实例，不同故障率
for i in {0..19}; do
  port=$((19000 + i))
  
  # 分3组：稳定（0-9）、波动（10-14）、差（15-19）
  if [ $i -lt 10 ]; then
    mode="healthy"
    latency_min=50
    latency_max=150
  elif [ $i -lt 15 ]; then
    mode="flaky"
    latency_min=100
    latency_max=300
  else
    mode="rate_limited"
    latency_min=200
    latency_max=500
  fi
  
  MOCK_PORT=$port \
  MOCK_TOKEN="mock-supplier-$i" \
  nohup python3 server-v2.py > /tmp/mock-$port.log 2>&1 &
  
  echo "Mock-$i (port $port, mode=$mode) started"
  
  # 启动后设置状态
  sleep 1
  curl -sf -X POST http://localhost:$port/admin/state \
    -d "{\"mode\":\"$mode\",\"latency_min_ms\":$latency_min,\"latency_max_ms\":$latency_max}" \
    >/dev/null 2>&1 || true
done

echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "✅ 20个Mock供应商已启动"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"

# 健康检查
sleep 3
healthy=0
for i in {0..19}; do
  port=$((19000 + i))
  if curl -sf http://localhost:$port/healthz >/dev/null 2>&1; then
    healthy=$((healthy + 1))
  fi
done

echo "健康检查: $healthy/20 个可用"
EOF

# 4. 本地验证可达性
echo "━━━ 本地验证30节点Mock可达性 ━━━"
for port in 19000 19005 19010 19015 19019; do
  if curl -sf http://192.168.31.30:$port/healthz >/dev/null 2>&1; then
    echo "  ✅ Mock-$port 可达"
  else
    echo "  ❌ Mock-$port 不可达（检查防火墙）"
  fi
done
```

**验收标准**：
- ✅ 20/20个Mock启动成功
- ✅ 本地可访问 `http://192.168.31.30:19000/healthz`
- ✅ Mock分3组（稳定/波动/差）配置不同故障率

---

### Step 3: 生成Demo数据集（20分钟）

**方案A：从211生产DB导出（需API key）**

```bash
# 1. 在211上创建测试租户（需要数据库访问权限）
ssh 211 << 'EOF'
# 连接PostgreSQL
psql -U llm_gateway_user -d production << SQL
-- 创建测试租户
INSERT INTO tenants (id, name, created_at) 
VALUES ('test-tenant-001', 'Test Tenant', NOW())
ON CONFLICT (id) DO NOTHING;

-- 创建测试API key
INSERT INTO api_keys (key, tenant_id, created_at, expires_at)
VALUES ('sk-test-demo-001', 'test-tenant-001', NOW(), NOW() + INTERVAL '7 days')
ON CONFLICT (key) DO NOTHING;

SELECT key FROM api_keys WHERE tenant_id = 'test-tenant-001';
SQL
EOF

# 2. 导出匿名化会话样本
ssh 211 << 'EOF'
psql -U llm_gateway_user -d production -c "
COPY (
  SELECT 
    messages,
    tokens_used,
    model
  FROM sessions 
  WHERE created_at > NOW() - INTERVAL '7 days'
  AND tenant_id NOT IN ('sensitive-tenant-1', 'sensitive-tenant-2')
  ORDER BY RANDOM()
  LIMIT 1000
) TO '/tmp/real_sessions.jsonl' WITH (FORMAT text);
"

# 脱敏处理（替换PII）
cat /tmp/real_sessions.jsonl | \
  sed 's/email@example\.com/test@example.com/g' | \
  sed 's/[0-9]\{11\}/13800000000/g' > /tmp/real_sessions_sanitized.jsonl

# 分类：短/长/大内容
python3 << 'PYTHON'
import json
short, long, large = [], [], []
with open('/tmp/real_sessions_sanitized.jsonl') as f:
    for line in f:
        data = json.loads(line)
        tokens = data.get('tokens_used', 0)
        if tokens < 100:
            short.append(data)
        elif tokens < 2000:
            long.append(data)
        else:
            large.append(data)

with open('/tmp/demo_short.jsonl', 'w') as f:
    for item in short[:30]:
        f.write(json.dumps(item) + '\n')

with open('/tmp/demo_long.jsonl', 'w') as f:
    for item in long[:50]:
        f.write(json.dumps(item) + '\n')

with open('/tmp/demo_large.jsonl', 'w') as f:
    for item in large[:20]:
        f.write(json.dumps(item) + '\n')

print(f"✅ 生成Demo数据集: {len(short[:30])} 短会话, {len(long[:50])} 长会话, {len(large[:20])} 大内容")
PYTHON
EOF

# 3. 下载到本地
scp root@192.168.31.211:/tmp/demo_*.jsonl ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go/tests/phase1/data/
```

**方案B：合成Demo数据（备选）**

```bash
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go
mkdir -p tests/phase1/data

python3 << 'PYTHON'
import json

# 短会话（1-10轮）
short_sessions = []
for i in range(30):
    session = {
        "messages": [
            {"role": "user", "content": f"Hello, test {i}"},
            {"role": "assistant", "content": f"Hi, response {i}"}
        ],
        "tokens_used": 20 + i * 2,
        "model": "gpt-4o"
    }
    short_sessions.append(session)

with open('tests/phase1/data/demo_short.jsonl', 'w') as f:
    for s in short_sessions:
        f.write(json.dumps(s) + '\n')

# 长会话（10-50轮）
long_sessions = []
for i in range(50):
    messages = []
    for j in range(10 + i % 40):
        messages.append({"role": "user", "content": f"Question {j}"})
        messages.append({"role": "assistant", "content": f"Answer {j}"})
    
    session = {
        "messages": messages,
        "tokens_used": 500 + i * 30,
        "model": "gpt-4o"
    }
    long_sessions.append(session)

with open('tests/phase1/data/demo_long.jsonl', 'w') as f:
    for s in long_sessions:
        f.write(json.dumps(s) + '\n')

# 大内容（>2000 tokens）
large_sessions = []
for i in range(20):
    content = " ".join([f"word{j}" for j in range(500)])  # ~2000 tokens
    session = {
        "messages": [
            {"role": "user", "content": content},
            {"role": "assistant", "content": f"Long response {i}"}
        ],
        "tokens_used": 2500 + i * 100,
        "model": "gpt-4o"
    }
    large_sessions.append(session)

with open('tests/phase1/data/demo_large.jsonl', 'w') as f:
    for s in large_sessions:
        f.write(json.dumps(s) + '\n')

print("✅ 合成Demo数据集完成")
PYTHON
```

---

### Step 4: 部署32个调用方Agent到32节点（15分钟）

```bash
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go

# 1. 创建负载生成脚本
cat > /tmp/load-generator.py << 'PYTHON'
#!/usr/bin/env python3
import asyncio
import aiohttp
import json
import sys
import time
from pathlib import Path

GATEWAY_URL = "http://192.168.31.211:8783"
API_KEY = sys.argv[1] if len(sys.argv) > 1 else "sk-test-demo-001"
DATA_FILE = sys.argv[2] if len(sys.argv) > 2 else "tests/phase1/data/demo_long.jsonl"

async def send_request(session, data, agent_id):
    headers = {
        "Content-Type": "application/json",
        "Authorization": f"Bearer {API_KEY}"
    }
    payload = {
        "model": data.get("model", "gpt-4o"),
        "messages": data["messages"],
        "max_tokens": 100
    }
    
    start = time.time()
    try:
        async with session.post(f"{GATEWAY_URL}/v1/chat/completions", 
                               json=payload, headers=headers, timeout=30) as resp:
            result = await resp.json()
            latency = (time.time() - start) * 1000
            return {
                "agent_id": agent_id,
                "status": resp.status,
                "latency_ms": latency,
                "success": resp.status == 200
            }
    except Exception as e:
        return {
            "agent_id": agent_id,
            "status": 0,
            "latency_ms": (time.time() - start) * 1000,
            "success": False,
            "error": str(e)
        }

async def run_agent(agent_id, data_file, num_requests=10):
    # 加载数据
    with open(data_file) as f:
        data = [json.loads(line) for line in f]
    
    async with aiohttp.ClientSession() as session:
        tasks = []
        for i in range(num_requests):
            task = send_request(session, data[i % len(data)], agent_id)
            tasks.append(task)
        
        results = await asyncio.gather(*tasks)
        
        success_count = sum(1 for r in results if r["success"])
        avg_latency = sum(r["latency_ms"] for r in results) / len(results)
        
        print(f"Agent-{agent_id}: {success_count}/{num_requests} 成功, 平均延迟={avg_latency:.0f}ms")
        return results

if __name__ == "__main__":
    agent_id = int(sys.argv[3]) if len(sys.argv) > 3 else 0
    asyncio.run(run_agent(agent_id, DATA_FILE, num_requests=10))
PYTHON

chmod +x /tmp/load-generator.py

# 2. 同步到32节点
scp /tmp/load-generator.py root@192.168.31.32:/opt/load-generator.py
scp -r tests/phase1/data root@192.168.31.32:/opt/demo-data/

# 3. 在32节点安装依赖
ssh root@192.168.31.32 "python3 -m pip install aiohttp --break-system-packages || (python3 -m venv /opt/venv && source /opt/venv/bin/activate && pip install aiohttp)"

# 4. 启动32个Agent实例
ssh root@192.168.31.32 << 'EOF'
set -e

# 获取测试API key（从参数传入或使用默认）
API_KEY="${1:-sk-test-demo-001}"

for i in {0..31}; do
  nohup python3 /opt/load-generator.py "$API_KEY" /opt/demo-data/demo_long.jsonl $i \
    > /tmp/agent-$i.log 2>&1 &
  echo "Agent-$i 已启动 (PID=$!)"
done

echo "✅ 32个Agent已启动"
EOF
```

---

### Step 5: 执行三机并发压测（30分钟）

```bash
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go

# 1. 配置211网关指向30节点的Mock
# （需要修改211上的配置文件，或通过Admin API动态配置）

# 2. 启动监控（Prometheus + Grafana）
# 在211上部署（或本地）
docker-compose -f docker-compose.monitoring.yml up -d

# 3. 执行压测
# 32个Agent × 100请求 = 3200请求
ssh root@192.168.31.32 << 'EOF'
API_KEY="sk-test-demo-001"

echo "━━━ 开始三机并发压测 ━━━"
start=$(date +%s)

# 并发启动32个Agent
for i in {0..31}; do
  python3 /opt/load-generator.py "$API_KEY" /opt/demo-data/demo_long.jsonl $i \
    > /tmp/压测-agent-$i.log 2>&1 &
done

# 等待所有Agent完成
wait

end=$(date +%s)
duration=$((end - start))

echo "━━━ 压测完成 ━━━"
echo "总耗时: ${duration}秒"

# 聚合结果
success=$(grep "成功" /tmp/压测-agent-*.log | awk -F'/' '{sum+=$1} END {print sum}')
total=$(grep "成功" /tmp/压测-agent-*.log | awk -F'/' '{sum+=$2} END {print sum}')
echo "成功率: $success/$total"
EOF

# 4. 采集监控数据
curl -s "http://192.168.31.211:9090/api/v1/query?query=gateway_request_total" | jq .

# 5. 生成最终报告
cat > tests/phase1/distributed-test-report.md << 'EOF'
# 三机分布式压测报告

**执行时间**: $(date)
**拓扑**: 211网关 + 30供应商(20个Mock) + 32调用方

## 配置

| 节点 | IP | 角色 | 实例数 |
|------|-----|------|-------|
| 211 | 192.168.31.211:8783 | 网关 | 1 |
| 30 | 192.168.31.30 | Mock供应商 | 20 (19000-19019) |
| 32 | 192.168.31.32 | 调用方Agent | 32 |

## 结果

[TODO: 填写实际测试结果]

- 总请求数: _____
- 成功率: _____%
- P50延迟: _____ms
- P95延迟: _____ms
- QPS: _____

EOF
```

---

## 三、验收标准

### 最终交付物checklist

- [ ] 30节点：20个Mock供应商运行（19000-19019）
- [ ] 32节点：32个Agent实例部署
- [ ] Demo数据集：100个会话（30短+50长+20大）
- [ ] 三机压测报告：`tests/phase1/distributed-test-report.md`
- [ ] 监控数据：Prometheus导出的指标
- [ ] Git提交：补充报告推送至main分支

---

## 四、故障排查

### 问题1：SSH连接失败

**症状**：`Permission denied (publickey,password)`

**解决**：
```bash
# 检查密钥权限
chmod 600 ~/.ssh/id_ed25519
chmod 600 ~/.ssh/id_rsa

# 使用密码登录后手工配置
ssh root@192.168.31.30
mkdir -p ~/.ssh
chmod 700 ~/.ssh
cat >> ~/.ssh/authorized_keys << 'EOF'
<本机公钥内容>
EOF
chmod 600 ~/.ssh/authorized_keys
```

### 问题2：Mock启动失败

**症状**：`/healthz` 返回空或超时

**解决**：
```bash
# 检查日志
ssh root@192.168.31.30 "tail -50 /tmp/mock-19000.log"

# 检查端口占用
ssh root@192.168.31.30 "ss -tlnp | grep 19000"

# 重启Mock
ssh root@192.168.31.30 "pkill -f server-v2.py && cd /opt/llm-mocks && nohup python3 server-v2.py &"
```

### 问题3：211认证失败

**症状**：`401 Unauthorized`

**解决**：
- 在211 PostgreSQL中创建测试租户和API key
- 或使用现有测试key（需向运维索取）

---

## 五、时间预估

| 步骤 | 预计时间 | 累计时间 |
|------|---------|---------|
| SSH配置 | 5分钟 | 5分钟 |
| 30节点Mock部署 | 15分钟 | 20分钟 |
| Demo数据集生成 | 20分钟 | 40分钟 |
| 32节点Agent部署 | 15分钟 | 55分钟 |
| 三机压测执行 | 30分钟 | 85分钟 |
| 监控配置 | 15分钟 | 100分钟 |
| 报告生成 | 20分钟 | 120分钟 |

**总计**: ~2小时

---

**生成时间**: 2026-12-08 01:05 CST  
**生成人**: 龙王  
**状态**: 待执行

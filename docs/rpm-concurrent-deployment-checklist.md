# RPM+Concurrency 复合闸部署前检查清单

> **第二轮审计注（2026-12-28）**：§3.1 要求按 Sentinel/Cluster 验证 Redis HA，但当前网关实现使用
> 单节点 `*redis.Client`（`cmd/gateway/main_dispatch_backend.go`），Redis Cluster 下 Lua 动态 key
> `key..":seq"` 还会触发 CROSSSLOT；本轮未实现 Sentinel/Cluster 支持。该检查项应视为未满足的
> 部署前提，而非现有能力说明。另见 `docs/audit/2026-12-28-代码对齐第二轮与批判式审计.md`。


**版本**: 1.0  
**日期**: 2026-12-28  
**关联提交**: 83c45d2ec1 → f1a9269447

---

## 一、P0 验证结果（已完成）

### 1.1 测试套件验证 ✓

```bash
# 执行命令
go test ./domains/dispatch/ -run 'Composite|RPM' -count=1

# 结果
✓ 所有测试通过（34.059s）
✓ Race detector 核心路径通过（4.342s）
✓ RPM 滑动窗口实测 40/40 请求符合预期
✓ 跨实例协调测试通过（无乘数效应）
✓ Redis 故障 fail-closed 验证通过
✓ 并发槽立即释放验证通过
```

### 1.2 前端集成验证 ✓

**类型定义完整性**:
- ✓ `ProviderCredential` 接口包含全部 5 个新字段
- ✓ `updateCredential` 函数参数完整
- ✓ 客户端前置校验与服务端一致

**保存逻辑验证**:
- ✓ CredsTab.vue 正确传递 concurrency_mode/rpm_limit/tpm_limit/max_queue_depth/max_queue_wait_ms
- ✓ 复合模式双限额前置校验存在（L525-534）

### 1.3 代码质量评估 ✓

- ✓ 架构设计：先并发后 RPM，顺序正确
- ✓ 资源管理：RPM 饱和立即释放并发槽
- ✓ 失败模式：Redis 故障 fail-closed

---

## 二、P0 发现的缺陷与风险

### 2.1 ⚠ PATCH 端点校验不完整（中等风险）

**位置**: `admin/provider_credential.go:532` (updateCredential)

**问题描述**:
- POST 端点（创建凭据）有显式双限额校验（L138-145）
- PATCH 端点（更新凭据）**仅依赖数据库 CHECK 约束**
- 无应用层错误消息提示

**影响**:
- 前端发送 `rpm_and_concurrent` + `rpm_limit=0` 时，会收到 PG CHECK 约束错误而非友好提示
- 错误消息可能暴露内部约束名

**缓解措施**:
- V373 迁移的 CHECK 约束会兜底拒绝非法数据
- 前端已有客户端校验（CredsTab.vue:525-534）

**建议修复** (非阻塞):
```go
// admin/provider_credential.go updateCredential 函数
// 在 L573 之后添加：
if req.ConcurrencyMode != nil && *req.ConcurrencyMode == "rpm_and_concurrent" {
    // 需要读取当前值来判断最终状态
    // 如果请求只更新了 mode 而未更新 limits，需要验证数据库现有值
    // 建议在事务内 SELECT 后进行校验
}
```

### 2.2 ⚠ 准入到发送时序差（需生产实测）

**代码分析结果**:
- L570 (Acquire) → L742 (forwardFunc) 间隙 172 行
- 理论耗时：50-300μs（无争用）
- 潜在阻塞点：
  - `liveactions.Emit` (L617) 如果订阅者慢
  - `qr.emitObservation` (L626) 如果观察者慢

**需要实测**:
```bash
# 生产环境添加日志
// forwarder.go:570 之后
admitTime := time.Now()

// forwarder.go:742 之前
sendTime := time.Now()
gap := sendTime.Sub(admitTime)
if gap > 10*time.Millisecond {
    slog.Warn("admission-to-send gap exceeded 10ms", 
        "gap_ms", gap.Milliseconds(), "credential_id", cf.cred.CredentialID)
}
```

**可接受阈值**:
- p99 < 50ms：可接受（40 RPM = 1.5s 间隔）
- p99 > 100ms：需优化（高负载下会累积偏差）

---

## 三、P1 生产环境检查项

### 3.1 Redis HA 配置确认

#### 检查命令（需运维执行）

```bash
# 1. 确认 Redis 部署模式
redis-cli INFO replication

# 预期输出（Sentinel 模式）:
# role:master
# connected_slaves:2
# ...

# 预期输出（Cluster 模式）:
# cluster_enabled:1
# ...

# 2. 测试主节点故障切换（需变更窗口）
# a. 记录当前主节点
redis-cli INFO replication | grep role

# b. 模拟故障（仅测试环境）
redis-cli DEBUG sleep 30  # 触发 Sentinel 切换

# c. 监控网关日志
tail -f /var/log/llm-gateway/gateway.log | grep "ErrGovernorUnavailable\|redis"

# d. 测量切换窗口
# 预期：< 10 秒恢复
```

#### 验收标准

- [ ] Redis 部署模式已确认（Sentinel/Cluster/单点）
- [ ] 单点模式 → **阻塞部署**（无 HA，故障即全站不可用）
- [ ] Sentinel/Cluster → 继续下一步
- [ ] 故障切换时间 < 30s
- [ ] 网关在切换期间返回 `ErrGovernorUnavailable`（fail-closed）

### 3.2 V373 迁移执行确认

#### 检查 SQL（需 DBA 执行）

```sql
-- 1. 确认迁移已执行
SELECT version, success, executed_at 
FROM schema_migrations 
WHERE version = 373;

-- 预期结果：1 行，success=true

-- 2. 确认 CHECK 约束已生效
SELECT conname, pg_get_constraintdef(oid) AS definition
FROM pg_constraint
WHERE conrelid = 'public.credentials'::regclass
  AND conname IN ('chk_credentials_concurrency_mode', 
                  'chk_credentials_rpm_and_concurrent_limits');

-- 预期结果：2 行
-- chk_credentials_concurrency_mode: 
--   CHECK (concurrency_mode IN ('concurrency', 'rpm', 'tpm', 'rpm_and_concurrent', 'disabled'))
-- chk_credentials_rpm_and_concurrent_limits:
--   CHECK (concurrency_mode IS DISTINCT FROM 'rpm_and_concurrent' 
--          OR (rpm_limit > 0 AND concurrency_limit > 0))

-- 3. 验证约束有效性（非生产）
-- 测试环境执行以下 INSERT，应被拒绝：
INSERT INTO credentials (provider_id, label, secret_ciphertext, 
                         concurrency_mode, rpm_limit, concurrency_limit)
VALUES (1, 'test-composite', 'dummy', 'rpm_and_concurrent', 0, 10);

-- 预期错误：
-- ERROR: new row violates check constraint "chk_credentials_rpm_and_concurrent_limits"

-- 4. 检查现有数据
SELECT id, label, concurrency_mode, rpm_limit, concurrency_limit
FROM credentials
WHERE concurrency_mode = 'rpm_and_concurrent';

-- 预期结果：0 行（首次部署）或所有行符合 rpm_limit > 0 AND concurrency_limit > 0
```

#### 验收标准

- [ ] `schema_migrations.version=373` 存在且 `success=true`
- [ ] 两个 CHECK 约束已创建
- [ ] 约束定义与 V373.sql 一致
- [ ] 测试插入被正确拒绝（测试环境）
- [ ] 现有 `rpm_and_concurrent` 凭据（如有）符合双限额要求

### 3.3 告警覆盖确认

#### 需要的告警规则

```yaml
# 1. ErrGovernorUnavailable 告警（Redis 故障）
- alert: LLMGatewayGovernorUnavailable
  expr: |
    rate(llm_gateway_governor_errors_total{error="unavailable"}[5m]) > 0.1
  for: 1m
  labels:
    severity: critical
  annotations:
    summary: "网关 Governor 不可用（Redis 故障或超时）"
    description: "过去 5 分钟内 Governor 不可用错误率 > 10%，请检查 Redis 连接"

# 2. RPM 准入拒绝率监控
- alert: LLMGatewayHighRPMRejection
  expr: |
    rate(llm_gateway_pace_timeout_total[5m]) / rate(llm_gateway_requests_total[5m]) > 0.2
  for: 5m
  labels:
    severity: warning
  annotations:
    summary: "RPM 限流拒绝率过高"
    description: "凭据 {{ $labels.credential_id }} 的 RPM 拒绝率 > 20%，可能需要提高限额"

# 3. 并发槽饱和监控
- alert: LLMGatewayConcurrencySaturated
  expr: |
    llm_gateway_credential_queue_depth > 50
  for: 2m
  labels:
    severity: warning
  annotations:
    summary: "凭据并发队列深度过高"
    description: "凭据 {{ $labels.credential_id }} 队列深度 > 50，考虑增加并发限制"

# 4. Redis 时钟偏差监控（需自定义采集器）
- alert: LLMGatewayRedisClockSkew
  expr: |
    llm_gateway_redis_clock_skew_ms > 100
  for: 5m
  labels:
    severity: warning
  annotations:
    summary: "Redis 实例间时钟偏差过大"
    description: "Redis 时钟偏差 {{ $value }}ms，可能影响 RPM 准确性"
```

#### Prometheus 指标检查

```bash
# 1. 确认 Governor 指标存在
curl -s http://localhost:9090/api/v1/label/__name__/values | grep llm_gateway_governor

# 预期输出包含：
# llm_gateway_governor_acquire_seconds
# llm_gateway_governor_errors_total
# llm_gateway_credential_queue_depth
# llm_gateway_in_flight

# 2. 确认 Redis backend 标签存在
curl -s 'http://localhost:9090/api/v1/query?query=llm_gateway_governor_acquire_seconds' | jq '.data.result[0].metric'

# 预期输出包含：
# {
#   "backend": "redis_enforce",
#   "mode": "rpm_and_concurrent",
#   "result": "success",
#   ...
# }
```

#### 验收标准

- [ ] `ErrGovernorUnavailable` 告警规则已配置
- [ ] RPM 拒绝率告警已配置
- [ ] 并发饱和告警已配置
- [ ] Prometheus 能查询到相关指标
- [ ] 告警通知渠道已测试（发送测试告警）

### 3.4 Redis 时钟偏差测量（可选）

#### 测量脚本

```bash
#!/bin/bash
# redis-clock-skew-check.sh

# Redis 实例列表（需运维提供）
REDIS_HOSTS=(
  "redis-01.example.com:6379"
  "redis-02.example.com:6379"
  "redis-03.example.com:6379"
)

echo "Measuring Redis TIME across instances..."
declare -a times

for host in "${REDIS_HOSTS[@]}"; do
  # 执行 TIME 命令，取秒部分
  time_sec=$(redis-cli -h ${host%%:*} -p ${host##*:} TIME | head -1)
  times+=("$time_sec")
  echo "$host: $time_sec"
done

# 计算最大偏差
max_time=${times[0]}
min_time=${times[0]}

for t in "${times[@]}"; do
  ((t > max_time)) && max_time=$t
  ((t < min_time)) && min_time=$t
done

skew=$((max_time - min_time))
echo "---"
echo "Max clock skew: ${skew}s"

if ((skew > 1)); then
  echo "⚠ WARNING: Clock skew exceeds 1 second"
  echo "  This may affect RPM window accuracy"
  echo "  Recommend: Enable NTP sync on all Redis hosts"
  exit 1
else
  echo "✓ Clock skew acceptable"
  exit 0
fi
```

#### 验收标准

- [ ] 时钟偏差 < 1s（理想 < 100ms）
- [ ] 偏差 > 1s → 启用 NTP 同步
- [ ] NTP 同步后重新测量

---

## 四、部署流程建议

### 4.1 预部署检查

```bash
# 1. 确认 P0 测试通过
go test ./domains/dispatch/ -run 'Composite|RPM' -count=1

# 2. 确认前端构建成功
cd web && npm run build

# 3. 确认迁移文件存在
ls -lh deploy/sql/migrations/V373__credentials_rpm_and_concurrent_mode.sql
ls -lh deploy/sql/migrations/V373__credentials_rpm_and_concurrent_mode.down.sql

# 4. 创建部署分支
git checkout -b deploy/rpm-concurrent-$(date +%Y%m%d)
git push origin deploy/rpm-concurrent-$(date +%Y%m%d)
```

### 4.2 灰度发布建议

**阶段 1: 测试环境全量部署**（1-2 天）
- 执行 V373 迁移
- 部署后端+前端
- 创建 1-2 个测试凭据，配置复合模式
- 生成 100-200 请求，观察指标

**阶段 2: 生产环境部署（仅代码，不启用）**（1 天）
- 部署后端+前端
- **不执行 V373 迁移**
- **不创建复合模式凭据**
- 观察是否有回归（现有凭据应无影响）

**阶段 3: 执行迁移，启用功能**（变更窗口）
- 低峰时段执行 V373 迁移
- 验证 CHECK 约束生效
- 创建 1 个低流量凭据测试
- 观察 24 小时

**阶段 4: 逐步扩大**
- 每天增加 2-3 个凭据
- 监控 RPM 准确性、并发队列深度
- 收集准入到发送时序数据

### 4.3 回滚计划

**场景 1: 部署后发现缺陷（未执行迁移）**
```bash
# 1. 回滚代码
git revert f1a9269447 3431503472 83c45d2ec1
git push

# 2. 重新部署旧版本
# （无需数据库操作）
```

**场景 2: 迁移后需要回滚**
```bash
# 1. 确认无复合模式凭据在使用
psql -c "SELECT COUNT(*) FROM credentials WHERE concurrency_mode='rpm_and_concurrent'"

# 2. 如有使用中凭据，先降级
psql -c "UPDATE credentials SET concurrency_mode='concurrency', rpm_limit=NULL 
         WHERE concurrency_mode='rpm_and_concurrent'"

# 3. 回滚迁移
psql -f deploy/sql/migrations/V373__credentials_rpm_and_concurrent_mode.down.sql

# 4. 回滚代码（同场景 1）
```

---

## 五、监控指标清单

### 5.1 关键指标

| 指标名称 | PromQL | 告警阈值 |
|---------|--------|---------|
| Governor 不可用率 | `rate(llm_gateway_governor_errors_total{error="unavailable"}[5m])` | > 0.1/s |
| RPM 拒绝率 | `rate(llm_gateway_pace_timeout_total{reason="rpm_saturated"}[5m])` | > 20% |
| 并发队列深度 | `llm_gateway_credential_queue_depth` | > 50 |
| 准入耗时 p99 | `histogram_quantile(0.99, llm_gateway_governor_acquire_seconds)` | > 1s |
| Redis 连接失败率 | `rate(redis_errors_total{operation="governor"}[5m])` | > 0.01/s |

### 5.2 健康检查脚本

```bash
#!/bin/bash
# health-check-rpm-concurrent.sh

echo "Checking RPM+Concurrent deployment health..."

# 1. 检查是否有复合模式凭据
count=$(psql -tA -c "SELECT COUNT(*) FROM credentials WHERE concurrency_mode='rpm_and_concurrent'")
echo "Composite mode credentials: $count"

if [ "$count" -eq 0 ]; then
  echo "✓ No composite credentials (expected for initial deployment)"
  exit 0
fi

# 2. 检查 Governor 错误率
errors=$(curl -s 'http://localhost:9090/api/v1/query?query=rate(llm_gateway_governor_errors_total[5m])' | jq -r '.data.result[0].value[1] // 0')
echo "Governor error rate: $errors/s"

if (( $(echo "$errors > 0.1" | bc -l) )); then
  echo "⚠ WARNING: High governor error rate"
  exit 1
fi

# 3. 检查 Redis 连接
redis-cli PING > /dev/null 2>&1
if [ $? -ne 0 ]; then
  echo "⚠ WARNING: Redis not reachable"
  exit 1
fi

echo "✓ Health check passed"
exit 0
```

---

## 六、常见问题排查

### Q1: 前端保存凭据时报 "invalid check constraint" 错误

**原因**: PATCH 端点未校验，错误来自数据库 CHECK 约束  
**解决**: 
1. 检查前端传参：rpm_limit 和 concurrency_limit 是否都 > 0
2. 检查浏览器 DevTools Network 面板，确认请求体包含两个字段
3. 临时绕过：修改 concurrency_mode 为 'concurrency' 或 'rpm'

### Q2: Redis 故障后所有请求失败

**预期行为**: 这是设计行为（fail-closed）  
**验证**: 检查日志是否包含 `ErrGovernorUnavailable`  
**恢复**: 修复 Redis 或切换到备节点

### Q3: RPM 限额设置为 40，但实际通过了 42 个请求

**原因**: 滑动窗口在窗口边界可能有 ±2 个请求的误差  
**可接受**: 误差 < 5%（40 ± 2）  
**不可接受**: 误差 > 10%（> 44 请求）→ 检查 Redis 时钟偏差

### Q4: 并发队列深度持续 > 100

**原因**: 并发限制设置过低或上游响应慢  
**排查**: 
1. 检查 `llm_gateway_in_flight` 是否等于 `concurrency_limit`
2. 检查上游平均响应时间
3. 考虑提高 `concurrency_limit` 或 `max_queue_wait_ms`

---

## 七、验收结论

### 生产就绪条件

- [ ] 所有 P0 测试通过
- [ ] V373 迁移已执行且验证通过
- [ ] Redis HA 已确认（非单点）
- [ ] 告警规则已配置且测试通过
- [ ] 灰度发布计划已审批
- [ ] 回滚预案已演练

### 风险评估

| 风险项 | 严重度 | 缓解措施 | 状态 |
|--------|--------|---------|------|
| Redis 单点故障 | 高 | 确认 HA 配置 | 待验证 |
| PATCH 端点校验缺失 | 中 | 前端校验 + DB CHECK 约束兜底 | 已缓解 |
| 准入时序漂移 | 低 | 生产实测 + 监控 | 待观察 |
| 时钟偏差影响准确性 | 低 | NTP 同步 + 监控 | 待验证 |

### 最终建议

**可以部署**，条件：
1. 完成 P1 检查（Redis HA、V373 迁移、告警）
2. 遵循灰度发布流程
3. 保持 24x7 监控覆盖

**暂缓部署**，如果：
1. Redis 是单点部署
2. 无法在变更窗口执行迁移
3. 告警系统未就绪

---

**文档版本**: 1.0  
**最后更新**: 2026-12-28 10:15  
**审计人员**: ZCode Audit Session  
**批准状态**: 待 Owner 审批

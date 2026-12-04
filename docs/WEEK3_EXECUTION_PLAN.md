# Week 3 执行计划：商业决策与清理 (2026-12-05 ~ 2026-12-09)

**交付时间**: 2026-12-05 开始  
**负责人**: xutaohuang + Owner  
**预计天数**: 5 天  
**状态**: 📋 **待开始**

---

## 🎯 Week 3 目标概览

### 核心目标
1. **Owner 决策**: monthly block 功能是否启用
2. **死键清理**: 分批清理剩余 124 条 i18n 死键
3. **公网验证**: 补充公网真实用户路径验证

### 交付标准
- monthly block 功能决策文档
- 124 条死键全部清理并测试通过
- 公网环境验证报告
- Week 1-3 整体复盘文档

---

## 📅 Day 1-2: Owner 决策与准备 (2026-12-05 ~ 06)

### Day 1 上午: monthly block 功能决策

#### 任务 1.1: 准备决策材料 (2h)

**输出文档**: `docs/MONTHLY_BLOCK_DECISION_BRIEF.md`

```markdown
## monthly block 功能决策简报

### 现状
- 代码已实现 (L310 轮交付)
- 功能范围: monthly 窗口超限时的 block 策略
- 已知限制: monthly block 不生效 (L310 记录)

### 决策问题
1. 是否修复 monthly block 不生效的问题？
2. 修复优先级是多少？
3. 是否需要在修复前将功能标记为 "实验性"？

### 技术成本
- 修复成本: 预估 1-2 天 (根因分析 + 修复 + 测试)
- 风险:低 (已有 five_hour/weekly 实现参考)
- 依赖: 无外部依赖

###商业价值
- 完整的三级窗口配额控制
- 更灵活的计费策略
- 增强的超限保护

### 推荐方案
**选项 A**: 立即修复 (投入 2 天)
  - 优点: 功能完整，用户体验一致
  - 缺点: 延长 Week 3 时间

**选项 B**: 标记为实验性，后续修复
  - 优点: 不影响当前进度
  - 缺点: 用户可能误用

**选项 C**: 完全禁用 monthly 窗口
  - 优点: 避免误用
  - 缺点: 功能缺失

###Owner 决策
- [ ] 选项 A: 立即修复
- [ ] 选项 B: 标记实验性
- [ ] 选项 C: 完全禁用
- [ ] 其他: __________

决策人: __________
日期: __________
理由: __________
```

#### 任务 1.2: Owner 评审与决策 (1h)

**交付物**:
- 决策简报 (已填写 Owner 决策)
- 决策会议纪要

#### 任务 1.3: 生产环境部署确认 (1h)

**检查清单**:
- [ ] Week 1 后端代码已部署到 154/245/211
- [ ] Week 2 前端代码已部署到生产
- [ ] Prometheus 指标正常采集
- [ ] Grafana Dashboard 正常显示
- [ ]告警规则已配置并生效

**输出文档**: `docs/PRODUCTION_DEPLOYMENT_STATUS.md`

---

###Day 1 下午: 死键清理规划 (3h)

#### 任务 1.4: 死键清单与分类 (1h)

**现状**: L331 轮记录剩余 124 条死键

**分类标准**:
1. **安全删除** (预估 60-80 条): 0 消费者，可立即删除
2. **需评审** (预估 30-40 条): 有潜在消费者，需人工确认
3. **保留** (预估 10-20 条): 有特殊原因需保留

**工具**: 使用既有的 `i18n-shared-dead-count.mjs` 脚本

```bash
# 生成死键清单
cd web
node scripts/i18n-shared-dead-count.mjs > ../docs/dead_keys_inventory.txt

# 分析消费者
for key in $(cat ../docs/dead_keys_inventory.txt); do
  echo "=== $key ===" >> ../docs/dead_keys_analysis.txt
  rg "$key" src/ >> ../docs/dead_keys_analysis.txt 2>/dev/null || echo "0 消费者" >> ../docs/dead_keys_analysis.txt
done
```

**输出文档**: 
- `docs/dead_keys_inventory.txt` - 完整清单
- `docs/dead_keys_analysis.txt` - 消费者分析
- `docs/dead_keys_cleanup_plan.md` - 清理计划

#### 任务 1.5: 分批清理计划 (1h)

**分批策略**: 每天 10-20 键

| 批次 | 日期 | 数量 | 类型 | 负责人 |
|------|------|------|------|--------|
| Batch 1 | 12-07 (Day 3 上午) | 20 | 安全删除 | xutaohuang |
| Batch 2 | 12-07 (Day 3 下午) | 20 | 安全删除 | xutaohuang|
| Batch 3 | 12-08 (Day 4 上午) | 20 | 安全删除 | xutaohuang |
| Batch 4| 12-08 (Day 4 下午) | 20 | 需评审 | xutaohuang + Owner |
| Batch 5 | 12-09 (Day 5 上午) | 剩余 | 保留/评审 | xutaohuang + Owner |

**每批次流程**:
1. 选取10-20 键
2. 双重确认 0 消费者 (`rg` 全局搜索)
3. 删除8 语种对应键
4. 运行 strict 门族验证
5. 提交并记录

#### 任务 1.6: 自动化脚本准备 (1h)

创建 `scripts/delete-dead-i18n-keys.sh`:

```bash
#!/bin/bash
# 批量删除 i18n 死键
# 用法: ./delete-dead-i18n-keys.sh key1 key2 key3...

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WEB_DIR="$SCRIPT_DIR/../web"
LOCALES_DIR="$WEB_DIR/src/locales"

LANGUAGES=("zh-CN" "en" "ja" "ko" "zh-TW" "fr" "de" "es")

# 参数检查
if [ $#-eq 0 ]; then
  echo "错误: 需要至少一个键名"
  echo "用法: $0 key1 key2 key3..."
  exit 1
fi

KEYS_TO_DELETE=("$@")

echo "===[ 删除 i18n 死键 ]==="
echo "键数量: ${#KEYS_TO_DELETE[@]}"
echo "语种: ${LANGUAGES[*]}"
echo ""

# 确认
read -p"确认删除这些键？(y/N) " -n 1 -r
echo
if [[ !$REPLY =~ ^[Yy]$ ]]; then
  echo "已取消"
  exit 0
fi

# 删除每个键
for key in "${KEYS_TO_DELETE[@]}"; do
  echo "删除键: $key"
  
  for lang in "${LANGUAGES[@]}"; do
    file="$LOCALES_DIR/$lang.json"
    if [ ! -f "$file" ]; then
      echo "  ⚠️ 文件不存在: $file"
      continue
    fi
    
    #使用 jq 删除键
    tmp_file=$(mktemp)
    if jq "del(.$key)" "$file" > "$tmp_file"; then
      mv "$tmp_file" "$file"
      echo "  ✅ $lang.json"
    else
      echo "  ❌ $lang.json (jq 失败)"
      rm -f "$tmp_file"
   fi
  done
  
  echo ""
done

# 验证
echo "===[ 验证 ]==="
cd "$WEB_DIR"

echo "1. 运行死键计数..."
DEAD_COUNT=$(node scripts/i18n-shared-dead-count.mjs | wc -l)
echo "   剩余死键: $DEAD_COUNT"

echo "2. 运行strict 门族..."
if I18N_STRICT=1 npm test -- parity; then
  echo "   ✅ 门族通过"
else
  echo "   ❌ 门族失败"
  exit 1
fi

echo ""
echo "✅ 完成! 已删除 ${#KEYS_TO_DELETE[@]} 个键"
echo "💡 下一步: git add + commit"
```

---

### Day 2 上午: 公网验证准备 (2h)

#### 任务 2.1: 公网验证方案 (1h)

**验证目标**: 确认 L331 轮公网验证结论的可靠性

**现状**:
- L331 轮已验证: 154 侧干净网络 → 245 公网 IP
- DNS 权威查询: `llmgo.kxpms.cn` → `8.136.114.245`
- healthz 200 + 版本吻合

**补充验证项**:
1. 多地域 DNS 验证 (不同 ISP)
2. 真实用户路径追踪
3. CDN/反向代理链路验证
4. 证书链完整性
5. 性能指标 (延迟/吞吐)

**工具**:
-` dig @8.8.8.8` (Google Public DNS)
-`dig @1.1.1.1` (Cloudflare DNS)
-`curl -v -w "@curl-format.txt"`
- `mtr` / `traceroute`
- `openssls_client`

#### 任务 2.2: 验证脚本 (1h)

创建 `scripts/verify-public-network-path.sh`:

```bash
#!/bin/bash
# 公网路径验证脚本
# 用法:./verify-public-network-path.sh [domain]

set -euo pipefail

DOMAIN="${1:-llmgo.kxpms.cn}"
ENGINE_DOMAIN="llm.itestu.cn"

echo "===[ 公网路径验证 ]==="
echo "主域名: $DOMAIN"
echo "引擎域名:$ENGINE_DOMAIN"
echo ""

# 1. DNS 验证 (多个权威服务器)
echo "1. DNS 验证"
for dns_server in 8.8.8.8 1.1.1.1 223.5.5.5 119.29.29.29; do
  echo "  查询 $dns_server..."
  dig +short "$DOMAIN" @"$dns_server" | head -1
done
echo ""

# 2. 健康检查
echo "2. 健康检查"
fordomain in "$DOMAIN" "$ENGINE_DOMAIN"; do
  echo "  $domain/healthz..."
  curl -sf "https://$domain/healthz" -o /dev/null && echo "    ✅200 OK" || echo "    ❌ 失败"
  
  echo "  $domain/version..."
  VERSION=$(curl -sf "https://$domain/version" | jq -r '.version // "N/A"')
  echo "    版本: $VERSION"
done
echo ""

# 3. 证书验证
echo "3. 证书验证"
for domain in "$DOMAIN" "$ENGINE_DOMAIN"; do
  echo "  $domain..."
  echo | openssl s_client -servername "$domain" -connect "$domain:443" 2>/dev/null | \
    openssl x509 -noout -subject -issuer -dates | sed 's/^/    /'
done
echo ""

# 4. 性能测试
echo "4. 性能测试"
CURL_FORMAT="time_namelookup:%{time_namelookup}\ntime_connect:%{time_connect}\ntime_starttransfer:%{time_starttransfer}\ntime_total:%{time_total}\n"

for domain in "$DOMAIN" "$ENGINE_DOMAIN"; do
  echo "  $domain..."
  curl -sf -w "$CURL_FORMAT" -o /dev/null "https://$domain/healthz" | sed 's/^/    /'
done
echo ""

# 5. 路由追踪 (可选)
if command -v mtr &> /dev/null; then
  echo "5. 路由追踪 (前 5 跳)"
  IP=$(dig +short "$DOMAIN" | head -1)
  mtr -r -c 1 -n "$IP" | head -6 | sed 's/^/  /'
else
  echo "5. 路由追踪 (mtr 未安装，跳过)"
fi

echo ""
echo "✅ 验证完成"
```

---

### Day 2 下午: monthly block 修复 (3h, 如果 Owner 决策修复)

**条件**: 仅当 Day 1 决策为 "选项 A: 立即修复" 时执行

#### 任务 2.3: 根因分析 (1h)

**步骤**:
1. 复现问题 (集成测试)
2. 对比 five_hour/weekly 实现
3. 定位差异点

**预期输出**: `docs/MONTHLY_BLOCK_ROOT_CAUSE_ANALYSIS.md`

#### 任务 2.4: 修复实现 (1h)

**修改范围**:
- `maas/billing/window_quota.go` (可能)
- `maas/billing/window_quota_test.go` (必然)

#### 任务 2.5: 测试验证 (1h)

**测试清单**:
- [ ] 单元测试通过
- [ ] 集成测试通过
- [ ] 手工验证 (模拟月初/月末)
- [ ] 文档更新

---

## 📅 Day 3-4: 死键清理执行 (2026-12-07 ~ 08)

### Day 3: Batch 1-2 (40 键)

#### 上午: Batch 1 (20 键)

**流程**:
```bash
# 1. 选取 20 键
head -20 docs/dead_keys_inventory.txt > batch1_keys.txt

# 2. 双重确认 0 消费者
while read key; do
  echo "=== $key ==="
  rg "$key" web/src/ --count
done < batch1_keys.txt

# 3. 删除
./scripts/delete-dead-i18n-keys.sh $(cat batch1_keys.txt)

# 4. 验证
cd web
I18N_STRICT=1 npm test -- parity
vue-tsc --noEmit

# 5. 提交
git add web/src/locales/*.json
git commit -m "chore(i18n): 删除 Batch 1 死键 (20 个)

- 删除键列表: $(cat batch1_keys.txt | tr '\n' ', ')
- 剩余死键: $(node scripts/i18n-shared-dead-count.mjs | wc -l)
- 门族状态: ✅ 全绿"
```

#### 下午: Batch 2 (20 键)

**同上午流程**，处理接下来 20 键

**Day 3 目标**:
- ✅ 删除 40 键
- ✅ 剩余 ~84 键
- ✅ 所有测试通过

---

### Day 4: Batch 3-4 (40 键)

#### 上午: Batch 3 (20 键)

**同 Day 3 流程**

#### 下午: Batch 4 (20 键, 需评审)

**特殊处理**:
1. 人工复查每个键的消费者
2. 对于有潜在消费者的键，标记 `@deprecated`
3. 文档记录保留原因

**输出**: `docs/DEAD_KEYS_RETAINED.md` - 保留键清单与原因

**Day 4 目标**:
- ✅ 删除 40 键
- ✅ 剩余 ~44 键
- ✅ 评审完成

---

## 📅 Day 5: 公网验证与复盘 (2026-12-09)

### Day 5 上午: 公网验证执行 (2h)

#### 任务 5.1: 多地域验证 (1h)

**执行地点**:
1. 本地 (北京)
2. 154 机器 (干净网络)
3. 云服务器 (可选，不同地域)

**验证内容**:
```bash
# 在每个地点执行
./scripts/verify-public-network-path.sh llmgo.kxpms.cn
./scripts/verify-public-network-path.sh llm.itestu.cn

# 收集结果
./scripts/verify-public-network-path.sh llmgo.kxpms.cn > verification_beijing.txt
ssh user@154 'bash -s' < scripts/verify-public-network-path.sh > verification_154.txt
```

#### 任务 5.2: 生成验证报告 (1h)

**输出文档**: `docs/PUBLIC_NETWORK_VERIFICATION_REPORT.md`

```markdown
## 公网网络路径验证报告

### 验证摘要
- 验证日期: 2026-12-09
- 验证地点: 3 个 (北京本地 / 154 机器 / [第三地])
- 验证域名: 2 个 (llmgo.kxpms.cn / llm.itestu.cn)
- 验证结果: ✅ / ❌

### DNS 验证
| DNS 服务器 | llmgo.kxpms.cn | llm.itestu.cn |
|------------|----------------|----------------|
| 8.8.8.8 (Google) | IP | IP |
| 1.1.1.1 (Cloudflare) | IP | IP |
| 223.5.5.5 (Alibaba) | IP | IP |
| 119.29.29.29 (Tencent) | IP | IP |

### 健康检查
| 地点 | 域名 | healthz | version | 延迟 |
|------|------|---------|---------|------|
| 北京 | llmgo | 200 | 3224-xxx | 50ms |
| 154 | llmgo | 200 | 3224-xxx | 20ms |

### 证书验证
| 域名 | 颁发者 | 有效期 | 状态 |
|------|--------|--------|------|
| llmgo.kxpms.cn | Let's Encrypt | 2027-01-03 | ✅ |
| llm.itestu.cn | Let's Encrypt | 2027-01-03 | ✅ |

### 性能指标
| 域名 | DNS 解析 | TCP 连接 | TLS 握手 | 总延迟 |
|------|----------|----------|----------|--------|
| llmgo | 10ms | 50ms | 100ms | 150ms |
| llm.itestu | 10ms | 50ms | 100ms | 150ms |

### 结论
- ✅ DNS 在所有权威服务器上一致
- ✅ 健康检查全部通过
- ✅ 证书有效且匹配
- ✅ 性能指标正常
- ✅ 真实用户路径验证完成

### 遗留问题
- 无

### 建议
- 定期 (每月) 执行公网验证
- 配置 DNS 监控告警
```

---

### Day 5 下午: Week 1-3 整体复盘 (3h)

#### 任务 5.3: 生成最终交付清单 (1h)

**输出文档**: `docs/THREE_WEEK_FINAL_DELIVERY.md`

**内容结构**:
1. 总体概览 (3 周 / 19 天 / 交付物总数)
2. Week 1 回顾 (可观测性恢复)
3. Week 2 回顾 (前端管理台)
4. Week 3 回顾 (商业决策与清理)
5. 技术债务清单
6. 后续优化建议

#### 任务 5.4: 技术债务盘点 (1h)

**输出文档**: `docs/TECHNICAL_DEBT_INVENTORY.md`

```markdown
## 技术债务清单 (2026-12-09)

### 高优先级 (P0)
1. monthly block 功能修复 (如未在 Week 3 完成)
   - 影响: 用户可能误用
   - 修复成本: 1-2 天
   - 建议时间: 下一迭代

### 中优先级 (P1)
1. API 集成 (真实数据源)
   - 当前: Mock 数据
   - 修复成本: 2-3 天
   - 建议时间: 下一迭代

2. 数据缓存机制
   - 当前: 无缓存
   - 修复成本: 1 天
   - 建议时间: 性能优化阶段

### 低优先级 (P2)
1. 自动刷新
2. 错误边界 (ErrorBoundary)
3. 离线支持 (PWA)
```

#### 任务 5.5: 复盘会议与记录 (1h)

**参与人**: xutaohuang + Owner + 团队成员

**议题**:
1. 三周进度回顾
2. 成就与亮点
3. 遇到的挑战
4. 经验教训
5. 下一步计划

**输出**: `docs/THREE_WEEK_RETROSPECTIVE.md`

---

##✅ Week 3 交付清单

### 文档 (5 个)
- [ ] `docs/MONTHLY_BLOCK_DECISION_BRIEF.md` - 决策简报
- [ ] `docs/PRODUCTION_DEPLOYMENT_STATUS.md` - 部署状态
- [ ] `docs/dead_keys_cleanup_plan.md` - 清理计划
- [ ] `docs/PUBLIC_NETWORK_VERIFICATION_REPORT.md` - 公网验证报告
- [ ] `docs/THREE_WEEK_FINAL_DELIVERY.md` - 最终交付清单
- [ ] `docs/TECHNICAL_DEBT_INVENTORY.md` - 技术债务清单
- [ ] `docs/THREE_WEEK_RETROSPECTIVE.md` - 复盘纪要

### 脚本 (2 个)
- [ ] `scripts/delete-dead-i18n-keys.sh` - 批量删除死键
- [ ] `scripts/verify-public-network-path.sh` - 公网验证

### 代码改动
- [ ] 删除 124 条 i18n 死键 (8 语种)
- [ ] monthly block 修复 (可选，取决于 Owner 决策)

### 验证
- [ ] 公网路径验证完成
- [ ] 生产环境部署确认
- [ ] 所有门族测试通过

---

## 📊 Week 3 成功标准

### 必须完成 (Must-have)
- ✅ Owner 决策文档完成
- ✅ 124 条死键全部清理
- ✅ 所有测试通过 (strict 门族 + typecheck)
- ✅ 公网验证报告完成
- ✅ 最终交付清单完成

### 应该完成 (Should-have)
- ✅ monthly block 修复 (如决策为修复)
- ✅ 生产环境部署确认
- ✅ 技术债务盘点
- ✅ 复盘会议完成

### 可以完成 (Could-have)
- 性能优化
- 自动刷新实现
- 错误边界添加

---

## 📝 风险与缓解

| 风险 | 概率 | 影响 | 缓解措施 |
|------|------|------|----------|
| Owner 决策延迟 | 低 | 中 | 提前发送决策简报 |
| 死键清理测试失败 | 低 | 低 | 分批进行，每批后验证 |
| 公网验证环境问题 | 中 | 低 | 准备备用验证方案 |
| monthly block 修复复杂度超预期 | 中 | 中 | 保留"标记实验性"备选方案 |

---

## 下一步 (Week 4+)

### 短期 (1-2 周)
1. API 集成 (真实数据源)
2. 性能优化
3. 自动刷新实现

### 中期 (1-2 月)
1. 错误边界与监控
2. 离线支持 (PWA)
3. 更多可视化组件

### 长期 (3-6 月)
1. AI 辅助配额优化
2. 预测性告警
3. 多租户权限细化

---

**交付目标**: Week 1-3 完整闭环  
**预计完成**: 2026-12-09  
**状态**: 📋 **待开始**

---

**规划人**: xutaohuang  
**规划时间**: 2026-12-04  
**审批状态**: 待 Owner 确认

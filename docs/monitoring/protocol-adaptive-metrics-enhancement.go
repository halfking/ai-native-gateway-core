// Package provider - 协议自适应监控指标增强方案
// 
// 状态: 未实施（需要代码变更+测试+部署）
// 优先级: P2（非紧急，apiclaude当前100%成功）
// 
// 背景:
// - 2026-12-01部署的协议自适应修复中，协议回退逻辑已实现
// - adaptive_protocol.go:60有Debug级别日志，但无Prometheus指标
// - 生产验证显示apiclaude 100%成功，协议回退未触发
// 
// 本文件展示如何添加协议回退相关的metrics，供未来实施参考。

package provider

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// ==================== 新增metrics定义 ====================

var (
	// protocolAdaptiveNegativeMemoryHitTotal 统计负向记忆命中导致的协议回退。
	//
	// 标签说明:
	//   provider_id: 供应商ID（如36=vapeur, 33370=apiclaude）
	//   rejected_protocol: 被负向记忆拒绝的协议（如"messages"）
	//   fallback_protocol: 回退到的基协议（通常是"completions"）
	//
	// 运维价值:
	// - 监控协议回退触发频率
	// - 识别哪些provider/protocol组合频繁触发回退
	// - 评估负向记忆的命中率和有效性
	//
	// 告警建议:
	//   rate(llmgw_protocol_adaptive_negative_memory_hit_total[5m]) > 10
	//   表示协议回退异常频繁，可能需要review provider配置
	protocolAdaptiveNegativeMemoryHitTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_protocol_adaptive_negative_memory_hit_total",
			Help: "Protocol fallback triggered by negative memory hit, by provider and protocols.",
		},
		[]string{"provider_id", "rejected_protocol", "fallback_protocol"},
	)

	// protocolAdaptiveResolutionTotal 统计所有协议解析决策。
	//
	// 标签说明:
	//   outcome: 解析结果
	//     - "kept_base": 推荐协议=基协议，无变更
	//     - "upgraded": 推荐协议>基协议，升级
	//     - "downgraded_negative_memory": 因负向记忆降级
	//     - "no_recommendation": 无自适应声明，保持原值
	//
	// 运维价值:
	// - 计算负向记忆命中率: downgraded / (upgraded + downgraded)
	// - 评估自适应系统的活跃度
	// - 识别配置问题（如全是no_recommendation表示声明未生效）
	//
	// 计算负向记忆命中率的PromQL:
	//   rate(llmgw_protocol_adaptive_resolution_total{outcome="downgraded_negative_memory"}[5m])
	//   /
	//   rate(llmgw_protocol_adaptive_resolution_total{outcome=~"upgraded|downgraded_negative_memory"}[5m])
	protocolAdaptiveResolutionTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_protocol_adaptive_resolution_total",
			Help: "Protocol resolution decisions during adaptive selection.",
		},
		[]string{"outcome"},
	)

	// protocolNegativeMemoryEntriesTotal 统计负向记忆写入次数。
	//
	// 标签说明:
	//   provider_id: 供应商ID
	//   protocol: 被记录为不支持的协议
	//   trigger: 触发来源（如"chat_executor", "probe_validation"）
	//
	// 运维价值:
	// - 监控负向记忆的写入活动
	// - 识别哪些provider的协议支持声明不准确
	// - 评估负向记忆的覆盖度
	protocolNegativeMemoryEntriesTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_protocol_negative_memory_entries_total",
			Help: "Protocol negative memory entries written to Redis.",
		},
		[]string{"provider_id", "protocol", "trigger"},
	)
)

// ==================== 代码集成点 ====================

// 修改点1: provider/adaptive_protocol.go:60-65
// 在负向记忆命中时记录metric
//
// 原代码:
//   if resolved != baseProtocol && isProtocolUnsupported(cands[i].ProviderID, cands[i].RawModel, resolved) {
//       slog.Debug("adaptive protocol: negative memory hit, fallback to base protocol", ...)
//       resolved = baseProtocol
//   }
//
// 修改后:
//   if resolved != baseProtocol && isProtocolUnsupported(cands[i].ProviderID, cands[i].RawModel, resolved) {
//       slog.Debug("adaptive protocol: negative memory hit, fallback to base protocol", ...)
//       protocolAdaptiveNegativeMemoryHitTotal.WithLabelValues(
//           strconv.Itoa(cands[i].ProviderID),
//           resolved,
//           baseProtocol,
//       ).Inc()
//       protocolAdaptiveResolutionTotal.WithLabelValues("downgraded_negative_memory").Inc()
//       resolved = baseProtocol
//   }

// 修改点2: provider/adaptive_protocol.go:68-73
// 在协议解析完成后记录outcome
//
// 在 if resolved == cands[i].Protocol { continue } 之前:
//   if resolved == baseProtocol {
//       protocolAdaptiveResolutionTotal.WithLabelValues("kept_base").Inc()
//   } else {
//       protocolAdaptiveResolutionTotal.WithLabelValues("upgraded").Inc()
//   }

// 修改点3: provider/protocol_negative_memory.go
// 在写入负向记忆时记录metric
//
// 在 recordProtocolUnsupported() 函数中，Redis SET成功后:
//   protocolNegativeMemoryEntriesTotal.WithLabelValues(
//       strconv.Itoa(providerID),
//       protocol,
//       trigger, // 需要添加trigger参数
//   ).Inc()

// ==================== 测试策略 ====================

// 1. 单元测试 (provider/adaptive_protocol_test.go):
//    - 测试负向记忆命中时metric计数增加
//    - 测试不同outcome场景的metric分类正确性
//    - 使用 prometheus/testutil 验证counter值
//
// 2. 集成测试:
//    - 模拟协议404响应，验证负向记忆写入和metric增长
//    - 验证后续请求触发回退，metric正确记录
//
// 3. 负载测试:
//    - 验证高并发下metric性能影响（预期可忽略，WithLabelValues有缓存）
//    - 验证metric cardinality不会爆炸（provider_id数量有限）

// ==================== 部署清单 ====================

// 1. 代码变更:
//    - provider/adaptive_protocol.go (3处添加metric记录)
//    - provider/protocol_negative_memory.go (1处添加metric记录)
//    - provider/adaptive_protocol_test.go (新增metric验证测试)
//
// 2. 告警规则更新:
//    - 添加 ProtocolAdaptiveFallbackFrequent 告警
//    - 添加 NegativeMemoryHitRateHigh 告警
//
// 3. Grafana仪表板:
//    - 协议回退趋势图
//    - 负向记忆命中率
//    - 各provider的协议支持准确率
//
// 4. 文档更新:
//    - 运维手册添加新指标说明
//    - Runbook添加协议回退排查步骤

// ==================== 告警规则示例 ====================

/*
# 添加到 claude-sonnet-5-5-alerts.yml

- alert: ProtocolAdaptiveFallbackFrequent
  expr: |
    rate(llmgw_protocol_adaptive_negative_memory_hit_total[5m]) > 1
  for: 10m
  labels:
    severity: warning
    component: protocol_adaptive
  annotations:
    summary: "协议回退触发频繁"
    description: "provider {{ $labels.provider_id }} 的 {{ $labels.rejected_protocol }} 协议频繁回退到 {{ $labels.fallback_protocol }}，请检查provider配置"

- alert: NegativeMemoryHitRateHigh
  expr: |
    rate(llmgw_protocol_adaptive_resolution_total{outcome="downgraded_negative_memory"}[10m])
    /
    rate(llmgw_protocol_adaptive_resolution_total{outcome=~"upgraded|downgraded_negative_memory"}[10m])
    > 0.5
  for: 15m
  labels:
    severity: warning
    component: protocol_adaptive
  annotations:
    summary: "负向记忆命中率过高"
    description: "过去15分钟内超过50%的协议升级尝试被负向记忆阻止，provider协议声明可能不准确"
*/

// ==================== Grafana面板PromQL示例 ====================

/*
# 面板1: 协议回退趋势（按provider）
sum by (provider_id, rejected_protocol) (
  rate(llmgw_protocol_adaptive_negative_memory_hit_total[5m])
)

# 面板2: 负向记忆命中率
rate(llmgw_protocol_adaptive_resolution_total{outcome="downgraded_negative_memory"}[5m])
/
rate(llmgw_protocol_adaptive_resolution_total{outcome=~"upgraded|downgraded_negative_memory"}[5m])

# 面板3: 协议解析outcome分布
sum by (outcome) (
  rate(llmgw_protocol_adaptive_resolution_total[5m])
)

# 面板4: 负向记忆写入活动
sum by (provider_id, protocol) (
  rate(llmgw_protocol_negative_memory_entries_total[5m])
)
*/

// ==================== 实施建议 ====================

// 优先级: P2（非紧急）
// 原因:
// - apiclaude当前100%成功，协议回退未触发
// - vapeur处于禁用状态（凭据无效）
// - 现有availability metrics已覆盖基础健康监控
//
// 实施时机:
// - 当vapeur重新启用时
// - 当添加新的自适应protocol支持时
// - 当需要深入分析协议选择行为时
//
// 实施步骤:
// 1. Review本文件的metrics定义和集成点
// 2. 在dev/staging环境实施并验证
// 3. 添加单元测试和集成测试
// 4. 更新告警规则和Grafana仪表板
// 5. 生产灰度部署，观察metric cardinality和性能影响
// 6. 文档化新指标的使用方法和告警含义

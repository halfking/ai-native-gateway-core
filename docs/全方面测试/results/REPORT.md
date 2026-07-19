# LLM Gateway 全场景测试报告

- 生成时间: 2026-07-20T07:19:40+08:00
- 测试结果目录: `/Users/xutaohuang/workspace/ai-native-tools/syncfield/llm-gateway-go-2/docs/全方面测试/results`
- 总场景数: 21  通过: 16  失败: 5

## 总体状态

🟡 总通过率：16/21

## 各场景验收详情

| 状态 | 场景 | 总请求 | 成功率(%) | 目标 | P99(ms) | 目标 | 描述 |
|---|---|---|---|---|---|---|---|
| PASS | `S01_baseline` | 840 | 100.0 ✓ | 99 | 271 ✓ | 1500 | 基准性能 |
| PASS | `S02_cost_route` | 818 | 100.0 ✓ | 99 | 267 ✓ | 1500 | 成本优化路由 |
| PASS | `S03_concurrency_diff` | 821 | 100.0 ✓ | 99 | 272 ✓ | 1500 | 并发能力差异化 |
| PASS | `S04_quota_failover` | 830 | 100.0 ✓ | 99 | 243 ✓ | 1500 | 配额耗尽与恢复 |
| FAIL | `S05_quality_penalty` | 528 | 100.0 ✓ | 97 | 3852 ✗ | 2500 | 延迟/质量降权 |
| FAIL | `S06_mixed_fault` | 465 | 100.0 ✓ | 94 | 3912 ✗ | 2500 | 混合故障韧性 |
| PASS | `S07_peak_dispatch` | 7021 | 100.0 ✓ | 99 | 1118 ✓ | 2500 | 高峰动态调度 |
| PASS | `S08_sticky` | 854 | 100.0 ✓ | 95 | 49 ✓ | 1500 | Sticky 连续性 |
| PASS | `S09_streaming` | 843 | 100.0 ✓ | 90 | 64 ✓ | 1500 | 流式 SSE |
| PASS | `S10_long_prompt` | 740 | 100.0 ✓ | 92 | 1027 ✓ | 2500 | 长 Prompt |
| PASS | `S11_quota_recovery` | 2579 | 100.0 ✓ | 99 | 331 ✓ | 1500 | 周期性配额恢复 |
| PASS | `S12_comprehensive` | 4866 | 100.0 ✓ | 98 | 4340 ✓ | 5000 | 全场景综合压测 (G组2-4s注入) |
| PASS | `S12_post_recovery` | 2962 | 100.0 ✓ | 98 | 1206 ✓ | 2500 | 全场景综合压测 (恢复) |
| FAIL | `S13_no_candidate` | 243 | 0.0 ✓ | 0 | 9798 ✗ | 5000 | 无可用节点  (预期失败) |
| FAIL | `S14_model_not_found` | 870 | 0.0 ✓ | 0 | 222 ✗ | 100 | 模型不存在  (预期失败) |
| PASS | `S15_cross_group_failover` | 743 | 100.0 ✓ | 99 | 673 ✓ | 3000 | 跨组故障迁移 |
| PASS | `S16_after_recharge` | 428 | 100.0 ✓ | 99 | 220 ✓ | 2500 | 配额快速恢复 (后) |
| PASS | `S16_before_recharge` | 426 | 100.0 ✓ | 99 | 91 ✓ | 2500 | 配额快速恢复 (前) |
Traceback (most recent call last):
  File "/Users/xutaohuang/workspace/ai-native-tools/syncfield/llm-gateway-go-2/docs/全方面测试/tools/validation_report.py", line 237, in <module>
    sys.exit(main() or 0)
             ~~~~^^
  File "/Users/xutaohuang/workspace/ai-native-tools/syncfield/llm-gateway-go-2/docs/全方面测试/tools/validation_report.py", line 191, in main
    f"{r['succ_pct']:.1f} {ok_pct} | {r['succ_pct_target']} | "
       ~^^^^^^^^^^^^
KeyError: 'succ_pct'

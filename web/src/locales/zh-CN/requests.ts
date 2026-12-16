// requests.ts — 请求日志页(RequestLogsView) + 抽屉详情(RequestLogDrawer) 文案。
// 命名空间：common 共享 / list 列表页 / detail 抽屉 / status 状态码 / errors 错误 kind /
// finish 上游结束原因 / compression 压缩策略 / session 会话总结。
// 命名以 backend 的 kind 字符串为 key，与 UI 文本解耦 — 调用方按需渲染。
export default {
  common: {
    loading: '加载中…',
  },
  list: {
    error: {
      scanningFailed: "数据加载异常：查询到 {count} 条记录，但无法正常显示。这通常是服务端数据格式问题，请联系管理员检查后端日志。",
    },
    // 2026-11-25：加载态与失败态文案（加载态按已等待秒数分档，见 utils/logsLoadingCopy.ts）。
    loading: {
      title: '正在加载请求日志…',
      slow: '正在查询，数据量较大，请稍候…',
      still: '仍在查询，请稍候…',
      elapsed: '已等待 {n} 秒',
      hint: '等待时间较长：可以缩小时间范围、减少过滤条件{probe}后重试',
      probeSuffix: '，或关闭「包含探测流量」',
    },
    // 查询失败 ≠ 没有数据：表格体的失败行不许写「无记录」。
    queryFailedRow: '查询失败，未取得数据（原因见上方提示）',
    filter: {
      keyAll: '全部 Key',
      providerAll: '全部供应商',
      credentialAll: '全部凭据',
      loadFailed: '供应商/凭据选项加载失败，下拉为空不代表真的没有',
      partialLoadFailed: '有 {count} 个供应商的凭据没加载出来（{names}），按它们筛选会得到不完整结果',
      keysLoadFailed: 'API 密钥列表加载失败，按该密钥筛选会得到零结果',
      timeOptions: {
        h1: '1小时',
        h6: '6小时',
        h24: '24小时',
        d3: '3天',
        d7: '7天',
        // 2026-08-09: 自然日历 preset (与上方滑窗并列显示在下拉中)
        today: '今天',
        thisWeek: '本周',
        thisMonth: '本月',
        thisYear: '今年',
        custom: '自定义',
      },
      // 2026-08-09: stats-overview 概览条 + stats-grid 拆分条 本地化
      inputTokenLabel: '输入 token',
      outputTokenLabel: '输出 token',
      cacheReadLabel: '缓存读 token',
      cacheWriteLabel: '缓存写 token',
      costLabel: '成本 USD',
      resultAll: '全部',
      resultRateLimited: '限流',
      errorAll: '全部错误',
      tokenSourceTitle: 'estimated = 本地估算（上游未返回 usage）',
      tokenSourceAll: 'Token来源',
      tokenSourceLlm: 'LLM返回',
      tokenSourceEstimated: '本地估算',
      // 2026-11-23: 用量趋势页六张排行卡片「点击 → 请求日志」的深链筛选标签。
      deepLink: {
        // ★ 2026-12-02: clientName = 客户端**身份**（zcode/go-client/pi/…）；
        //   clientModel = 客户端请求的**模型名**（claude-sonnet-5-5/…）⇒ 两个维度。
        clientName: '客户端',
        clientModel: '客户端请求的模型',
        endUser: '终端用户',
        org: '组织',
        apiKey: 'API 密钥',
        application: '应用',
        task: '任务',
      },
    },
    // 2026-08-09: 顶部突出显示的 stats-overview 三联概览卡
    stats: {
      totalRequests: '总请求数',
      totalTokens: '总 Token',
      totalCredits: '总积分',
      totalCreditsTitle: '当前过滤条件下全量命中行的积分合计',
      scopeAll: '全量命中行：与分页无关',
    },
    // 2026-11-21 统计口径对齐轮：包含探测开关（与 board 的 include_probes 同语义同命名）。
    // 2026-11-26 L89：修正文案失实（实测「含探测」少于 usage_facts 全量 6,282 条 / −3.3%，
    //   根因探测臂 INNER JOIN 只纳入有 fact 的行）⇒ 披露真实集合定义。
    probeScope: {
      label: '包含探测',
      badge: '含探测',
      hint: '开启后列表与统计包含业务请求与部分探测请求（探测请求仅包含有使用记录的请求；完整探测请求见供应商对账）；探测行的费用取自对账事实表，未落账的行费用为空',
    },
    trace: {
      sessionSummaryHint: '仅在会话 ID 筛选下可用',
      // 2026-08-06: 详情抽屉里「会话总结」按钮的标题与跳转提示。
      drawerSummaryButton: '摘要',
      generating: '总结中…',
      generate: '生成总结',
      exportMd: '导出 Markdown',
      exportTxt: '导出 TXT',
      writingMemora: '写入中…',
      writeMemora: '写入 Memora',
      memoraWritten: '已写入 Memora：{n} 条（{status}）',
      summaryRange: '范围：{from} ~ {to}：{n} 条',
    },
    table: {
      attachmentsTitle: '附件',
      noAttachments: '无附件',
    },
    summary: {
      // 生成会话总结 markdown 的章节标题（拼接在导出内容里）
      title: '# 会话总结',
      summaryHeading: '## 摘要',
      keyPointsHeading: '## 关键要点',
    },
  },
  // ── 枚举映射 ──────────────────────────────────────────────────────────────
  // 通用 request status
  // 上游 finish_reason
  // 后端错误 kind (KIND_* 常量)
  errorKind: {
    model_not_found: '模型未找到',
    provider_error: '供应商错误',
    auth_error: '认证失败',
    missing_key: '无Key',
    invalid_key: 'Key无效',
    auth_unavailable: '鉴权不可用',
    body_read_error: 'Body读取失败',
    body_too_large: 'Body过大',
    json_parse_error: 'JSON无效',
    rate_limit: '供应商限流',
    rate_limit_exceeded: '网关RPM限流',
    key_throttled: '密钥节流',
    budget_exhausted: '预算耗尽',
    insufficient_credits: '积分不足',
    timeout: '超时',
    canceled: '已取消',
    upstream_error: '上游错误',
    stream_error: '流中断',
    no_candidate: '无可用路由',
    session_forbidden: '会话无权',
    executor_unavailable: '执行器不可用',
    unknown_failure: '失败',
  },
  // 网关级错误 (带 gw_ 前缀)
  gwErrorKind: {
    gw_rpm_exceeded: '网关RPM限流',
    gw_concurrent_exceeded: '网关并发限流',
    gw_tpm_exceeded: '网关TPM限流',
    gw_limiter_unavailable: '限流后端不可用',
    gw_key_throttled: '密钥节流',
    gw_budget_exhausted: '预算耗尽',
    gw_no_candidate: '无可用路由',
    gw_session_forbidden: '会话无权',
    eof_without_done: '上游EOF无[DONE]',
    stream_timeout: '流超时',
    client_cancel: '客户端取消',
    client_disconnected: '客户端断连',
    no_deltas: '无内容块',
    invalid_first_chunk: '首块无效',
    invalid_json: 'JSON无效',
    upstream_5xx: '上游5xx',
    upstream_4xx: '上游4xx',
    unexpected_status: '状态异常',
    connection_reset: '连接重置',
    write_failed: '写入失败',
    hangup: '远端挂断',
    body_too_large: 'Body过大',
    eof_mid_tool_call: '工具调用中断',
    first_byte_timeout: '首字节超时',
  },
  // 压缩策略（用于 request.outbound_token_est_uses_strategy 等标签）
  // 详情抽屉里附加详情区
  detail_extra: {
    sessionIdTitleWithId: '会话 ID（按脉络筛选）\n{id}',
    taskIdTitleWithId: '任务 ID（仅筛此任务）\n{id}',
  },
  // 会话总结 marker 提示（详情抽屉上方）
  defaultTenantOptions: {
    whole: '整站数据',
    defaultTenant: '默认租户',
    tenantPrefix: '租户: {id}',
  },
  // 扁平化 key（RequestLogsView.vue 直接引用）
  collapse: '收起 ▲',
  delta_append: '增量拼接',
  estimatedNote: '估算值（上游未返回 usage，本地按字符/单词启发式估算）',
  expand: '展开 ▼',
  llmReported: 'LLM 返回值',
  llm_summary: 'LLM 摘要',
  mechanical_trim: '机械裁剪',
  memora_l1_inject: 'Memora 注入',
  mode_1_auto_threshold: '自动阈值',
  mode_2_on_4xx: '4xx 重试',
  noKey: '无 key',
  noKeyDetail: 'Key: 无',
  none: '—',
  noop: '未压缩',
  pendingPricingNoCurrency: '待定价',
  resultFailure: '失败',
  resultInProgress: '请求中',
  resultSuccess: '成功',
  same_session_delta: '同会话增量',
  sliding_window_count: '滑动窗口·消息数',
  sliding_window_idle: '滑动窗口·空闲',
  sliding_window_mechanical_trim: '滑动窗口·机械',
  sliding_window_token: '滑动窗口·token',
  table: {
    sessionTitleFallback: '尚无会话标题 —— 打开详情可查看本次请求',
  },
}
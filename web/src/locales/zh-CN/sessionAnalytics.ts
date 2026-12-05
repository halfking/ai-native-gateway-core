// sessionAnalytics.ts — 会话分析系统文案（源语种 zh-CN）。
//
// 键路径：sessionAnalytics.*（命名空间 = 本文件名，scanner.ts 依赖此约定）。
// ★ 8 语种必须逐字同构：键集合相同、占位符集合相同。
export default {
  title: '会话分析',
  topUsersTitle: 'Top10 活跃用户',
  nav: {    userRanking: '人员排行',
    userDetail: '人员详情',
    agentRanking: '智能体排行',
    modelRanking: '模型排行'
  },
  hint: {
    // 2026-11-21 对齐轮：top 模型 → usage-trends 深链提示
    modelTrend: '在用量趋势中查看该模型同窗口的请求/token/费用曲线'
  },

  top5: {
    title: "Top5 排行（模型 / 供应商 / 用户 / 任务）",
    scopeNote: "口径与本页上方统计一致：模型与供应商为请求级（按请求聚合），用户与任务为会话级（按会话聚合），两组不可相加。",
    models: "Top5 模型",
    providers: "Top5 供应商",
    users: "Top5 用户",
    tasks: "Top5 任务"
  },

  range: {
    label: '统计区间',
    start: '开始日期',
    end: '结束日期',
    preset7: '最近 7 天',
    preset30: '最近 30 天'
  },
  action: {
    refresh: '刷新数据',
    retry: '重新加载',
    reset: '清空筛选',
    back: '返回人员排行',
    viewDetail: '查看详情',
    viewAllUsers: '查看所有用户',
    viewAllModels: "查看所有模型"
  },
  // ── 多级看板范围选择器（2026-12-02 用户综合信息轮）────────────────
  // 统计面板口径披露（2026-12-03 审计收口轮）：org/user 两层 dashboard v2 暂不支持收窄。
  statsCaliber: {
    orgNotApplied: '会话统计面板暂不支持按组织收窄（显示的是[REDACTED:account]租户/全站口径），Top5 四卡已按所选组织过滤。',
    userNotApplied: '会话统计面板暂不支持按用户收窄（显示的是[REDACTED:account]租户/全站口径），Top5 四卡已按所选用户过滤。'
  },
  scope: {
    label: '看板范围',
    site: '全站',
    tenant: '租户',
    org: '组织',
    user: '用户',
    allTenants: '全部租户',
    allOrgs: '全部组织',
    tenantLocked: '本租户',
    ownerPlaceholder: '输入用户名（owner_user）…',
    summarySite: '全站（所有租户）',
    pickerTitle: '选择看板范围',
    pickerHint: '逐层选择组织与用户，确认后按所选范围过滤看板数据。',
    ownerSearchPlaceholder: '搜索用户名 / 显示名 / 邮箱…',
    allUsers: '全部用户',
    noOrgs: '该租户下暂无组织',
    noUsers: '没有匹配的用户',
    loadFailed: '列表加载失败，可重试',
    scopeOrgLabel: '组织',
    scopeUserLabel: '用户',
    backfill: '确认'
  },
  // 用户级视图操作条：「全量信息」三入口。
  ownerBar: {
    target: '目标用户',
    profile: '用量画像',
    requests: '请求列表',
    config: '配置管理'
  },
  metric: {    totalCost: '总花费',    sessionCount: '会话数',
    taskCount: '任务数',
    rank: '当前排名',
    rankChange: '排名变化',
    internalCost: '内部成本（美元）',
    externalCost: '外部成本（积分）'
  },

  trend: {
    sessions: '会话趋势',
    cost: '花费趋势',    tasks: '任务趋势',
    rank: '排名变化'
  },
  section: {    projects: '项目列表',
    tasks: '任务列表',
    models: '模型用量',
    apiKeys: 'API Key用量'
  },
  col: {
    rank: '排名',
    owner: '人员',
    email: '邮箱',
    project: '项目',
    task: '任务',
    agent: '智能体',
    model: '模型',
    provider: '供应商',
    sessions: '会话数',
    projects: '项目数',
    tasks: '任务数',
    tokens: 'tokens',
    cost: '花费',
    requests: '请求数',
    modelsCount: "模型数",
    users: '使用人数',
    cacheRate: '缓存命中率',
    avgDuration: '平均耗时',
    successRate: '成功率',
    lastActive: '最近活跃',
    latestTask: '最近任务',
    lastUsed: '最近使用',
    keyAlias: 'Key别名',
    keyID: 'Key ID',
    projectCount: '关联项目数',
    topProject: '主要项目',
    avgResponseTime: '平均响应时间'
  },
  filter: {
    project: '按项目筛选',
    sortBy: '排序依据',
    order: '排序方向',
    apply: '应用筛选'
  },
  sort: {
    sessions: '会话数',
    tokens: 'tokens',
    cost: '花费',
    cacheRate: '缓存命中率',
    successRate: '成功率',
    lastActive: '最近活跃',
    users: '使用人数',
    requests: '请求数',
    lastUsed: '最近使用'
  },
  order: {
    asc: '升序',
    desc: '降序'
  },
  unit: {
    seconds: '{value} 秒',
    milliseconds: '{value} 毫秒',
    percent: '{value}％',
    usd: '{value} 美元',
    credits: '{value} 积分'
  },
  costNote: 'USD 成本与积分分列。破折号表示该项缺少证据。',
  // ★ N9：外部成本为 0 时渲染「—」的原因（不是「测得为 0」）。
  externalCostNotCarried:
    '本视图尚未单独采集积分：积分写侧未落地，这里的「—」表示未采集，不是测得为 0。',
  state: {
    loading: '正在加载会话分析数据',
    loadingStats: '正在加载统计数据…',
    staleTitle: '聚合数据正在刷新',
    staleReason: '聚合视图的数据超出新鲜度预算，服务端已拒绝返回过期数字。请稍后重试。'
  },
  empty: {
    noResultOverview: '这个区间内还没有会话数据，换一个统计区间再看看。',
    noResultUserRanking: '这个区间内还没有人员产生过会话，先换个区间或清空项目筛选。',
    filteredUserRanking: '符合当前筛选条件的人员没有会话记录，清空项目筛选可以看到全部。',
    noResultUserDetail: '这位人员在所选区间内没有会话记录，换一个统计区间再看看。',
    noResultUserModels: '这位人员在所选区间内没有模型用量记录，换一个统计区间再看看。',
    noResultUserAPIKeys: '这位人员在所选区间内没有 API Key 使用记录，换一个统计区间再看看。',
    noResultUserProjects: '这位人员在所选区间内没有项目记录，换一个统计区间再看看。',
    noResultProjectTasks: '这个项目在所选区间内没有任务记录，换一个统计区间再看看。',
    noResultAgentRanking: '这个区间内还没有智能体被使用过，换一个统计区间再看看。',
    noResultModelRanking: '这个区间内还没有模型被调用过，换一个统计区间再看看。'
  },
  error: {    userRankingFailed: '人员排行没能加载出来，请重试',
    userDetailFailed: '人员详情没能加载出来，请重试',
    userModelsFailed: '模型用量没能加载出来，请重试',
    userAPIKeysFailed: 'API Key 用量没能加载出来，请重试',
    userProjectsFailed: '项目列表没能加载出来，请重试',
    projectTasksFailed: '任务列表没能加载出来，请重试',
    agentRankingFailed: '智能体排行没能加载出来，请重试',
    modelRankingFailed: '模型排行没能加载出来，请重试'
  }
  }

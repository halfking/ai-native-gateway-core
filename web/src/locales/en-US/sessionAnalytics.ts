// sessionAnalytics.ts — Session analytics copy (source locale en-US).
//
// Key shape must mirror zh-CN/sessionAnalytics.ts exactly: same key set and
// the same placeholder set per key.
export default {
  title: 'Session analytics',
  topUsersTitle: 'Top 10 Active Users',
  nav: {    userRanking: 'People ranking',
    userDetail: 'Person detail',
    agentRanking: 'Agent ranking',
    modelRanking: 'Model ranking'
  },
  hint: {
    modelTrend: 'View this model\'s request/token/cost curves for the same window in Usage Trends'
  },

  top5: {
    title: "Top 5 rankings (models / providers / users / tasks)",
    scopeNote: "Same basis as the statistics above: models and providers are request-level (aggregated by request), users and tasks are session-level (aggregated by session); the two groups must not be added together.",
    models: "Top 5 models",
    providers: "Top 5 providers",
    users: "Top 5 users",
    tasks: "Top 5 tasks"
  },

  range: {
    label: 'Reporting window',
    start: 'Start date',
    end: 'End date',
    preset7: 'Last 7 days',
    preset30: 'Last 30 days'
  },
  action: {
    refresh: 'Reload data',
    retry: 'Try again',
    reset: 'Clear filters',
    back: 'Back to people ranking',
    viewDetail: 'View details',
    viewAllUsers: 'View all users',
    viewAllModels: "View all models"
  },
  // Multi-level board scope selector (2026-12-02 unified user profile round).
  // 统计面板口径披露（2026-12-03 审计收口轮）：org/user 两层 dashboard v2 暂不支持收窄。
  statsCaliber: {
    orgNotApplied: 'The stats panel does not narrow by organization yet (it shows the tenant/site-wide caliber); the Top5 cards are filtered by the selected organization.',
    userNotApplied: 'The stats panel does not narrow by user yet (it shows the tenant/site-wide caliber); the Top5 cards are filtered by the selected user.'
  },
  scope: {
    label: 'Board scope',
    site: 'Site',
    tenant: 'Tenant',
    org: 'Organization',
    user: 'User',
    allTenants: 'All tenants',
    allOrgs: 'All organizations',
    tenantLocked: 'This tenant',
    ownerPlaceholder: 'Enter username (owner_user)…',
    summarySite: 'Site (all tenants)',
    pickerTitle: 'Select board scope',
    pickerHint: 'Pick organization and user step by step; the board filters by the selected scope after confirm.',
    ownerSearchPlaceholder: 'Search username / display name / email…',
    allUsers: 'All users',
    noOrgs: 'No organizations in this tenant',
    noUsers: 'No matching users',
    loadFailed: 'Failed to load list, retry available',
    scopeOrgLabel: 'Organization',
    scopeUserLabel: 'User',
    backfill: 'Confirm'
  },
  // User-level action bar: "full profile" trio.
  ownerBar: {
    target: 'Target user',
    profile: 'Usage profile',
    requests: 'Request list',
    config: 'Configuration'
  },
  metric: {    totalCost: 'Total spend',    sessionCount: 'Sessions',
    taskCount: 'Tasks',
    rank: 'Current rank',
    rankChange: 'Rank change',
    internalCost: 'Internal cost (USD)',
    externalCost: 'External cost (credits)'
  },

  trend: {
    sessions: 'Session trend',
    cost: 'Spend trend',    tasks: 'Task trend',
    rank: 'Rank movement'
  },
  section: {    projects: 'Project list',
    tasks: 'Task list',
    models: 'Model Usage',
    apiKeys: 'API Key Usage'
  },
  col: {
    rank: 'Rank',
    owner: 'Person',
    email: 'Email',
    project: 'Project',
    task: 'Task',
    agent: 'Agent',
    model: 'Model',
    provider: 'Provider',
    sessions: 'Sessions',
    projects: 'Projects',
    tasks: 'Tasks',
    tokens: 'tokens',
    cost: 'Spend',
    requests: 'Requests',
    modelsCount: "Models",
    users: 'People',
    cacheRate: 'Cache hit rate',
    avgDuration: 'Avg duration',
    successRate: 'Success rate',
    lastActive: 'Last active',
    latestTask: 'Latest task',
    lastUsed: 'Last used',
    keyAlias: 'Key Alias',
   keyID: 'Key ID',
    projectCount: 'Projects',
    topProject: 'Top Project',
    avgResponseTime: 'Avg Response Time'
 },
  filter: {
    project: 'Filter by project',
    sortBy: 'Sort by',
    order: 'Sort order',
    apply: 'Apply filters'
  },
  sort: {
    sessions: 'Sessions',
    tokens: 'tokens',
    cost: 'Spend',
    cacheRate: 'Cache hit rate',
    successRate: 'Success rate',
    lastActive: 'Last active',
    users: 'People',
    requests: 'Requests',
    lastUsed: 'Last used'
  },
  order: {
    asc: 'Ascending',
    desc: 'Descending'
  },
  unit: {
    seconds: '{value} s',
    milliseconds: '{value} ms',
    percent: '{value}%',
    usd: '${value}',
    credits: '{value} credits'
  },
  costNote: 'USD costs and credits are shown separately. A dash indicates missing evidence.',
  // ★ N9：外部成本为 0 时渲染「—」的原因（不是「测得为 0」）。
  externalCostNotCarried:
    'This view does not carry external credits separately yet: the credit write side is not in place, so "—" means "not collected", not "measured as zero".',
  state: {
    loading: 'Loading session analytics',
    loadingStats: 'Loading statistics…',
    staleTitle: 'Aggregates are being refreshed',
    staleReason:
      'The aggregate views are past their freshness budget, so the server refused to return stale numbers. Please try again shortly.'
  },
  empty: {
    noResultOverview: 'No sessions in this window. Try a different reporting window.',
    noResultUserRanking:
      'Nobody started a session in this window. Try a different window or clear the project filter.',
    filteredUserRanking:
      'No session records match the current filters. Clearing the project filter shows everyone.',
    noResultUserDetail: 'This person has no session records in the selected window. Try another window.',
    noResultUserModels: 'This person has no model usage records in the selected range; try a different range.',
    noResultUserAPIKeys: 'This person has no API key usage records in the selected range; try a different range.',
    noResultUserProjects:
      'This person has no project records in the selected window. Try another window.',
    noResultProjectTasks: 'This project has no task records in the selected window. Try another window.',
    noResultAgentRanking: 'No agent was used in this window. Try a different reporting window.',
    noResultModelRanking: 'No model was called in this window. Try a different reporting window.'
  },
  error: {    userRankingFailed: 'The people ranking could not be loaded. Please try again.',
    userDetailFailed: 'This person detail could not be loaded. Please try again.',
    userModelsFailed: 'Failed to load model usage. Please try again.',
    userAPIKeysFailed: 'Failed to load API key usage. Please try again.',
    userProjectsFailed: 'The project list could not be loaded. Please try again.',
    projectTasksFailed: 'The task list could not be loaded. Please try again.',
    agentRankingFailed: 'The agent ranking could not be loaded. Please try again.',
    modelRankingFailed: 'The model ranking could not be loaded. Please try again.'
  }
  }

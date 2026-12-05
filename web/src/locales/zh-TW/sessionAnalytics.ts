// sessionAnalytics.ts — 會話分析畫面的文案。
export default {
  title: '會話分析',
  topUsersTitle: 'Top10 活躍用戶',
  nav: {    userRanking: '人員排行榜',
    userDetail: '人員詳細',
    agentRanking: '智慧體排行榜',
    modelRanking: '模型排名'
  },
  hint: {
    // 2026-11-21 對齊輪：top 模型 → usage-trends 深鏈提示
    modelTrend: '在用量趨勢中檢視該模型同視窗的請求/token/費用曲線'
  },

  top5: {
    title: "Top 5 排行（模型 / 供應商 / 用戶 / 任務）",
    scopeNote: "口徑與本頁上方統計一致：模型與供應商為請求級（按請求聚合），用戶與任務為會話級（按會話聚合），兩組不可相加。",
    models: "Top 5 模型",
    providers: "Top 5 供應商",
    users: "Top 5 用戶",
    tasks: "Top 5 任務"
  },

  range: {
    label: '統計區間',
    start: '開始日期',
    end: '結束日期',
    preset7: '最近 7 日',
    preset30: '最近 30 日'
  },
  action: {
    refresh: '重新整理資料',
    retry: '重新載入',
    reset: '清除篩選條件',
    back: '返回人員排行榜',
    viewDetail: '檢視詳細資料',
    viewAllUsers: '查看所有用戶',
    viewAllModels: "檢視所有模型"
  },
  // ── 多級看板範圍選擇器（2026-12-02 用戶綜合資訊輪）────────────────
  // 统计面板口径披露（2026-12-03 审计收口轮）：org/user 两层 dashboard v2 暂不支持收窄。
  statsCaliber: {
    orgNotApplied: '會話統計面板暫不支援按組織收窄（顯示的是[REDACTED:account]租戶/全站口徑），Top5 四卡已按所選組織過濾。',
    userNotApplied: '會話統計面板暫不支援按使用者收窄（顯示的是[REDACTED:account]租戶/全站口徑），Top5 四卡已按所選使用者過濾。'
  },
  scope: {
    label: '看板範圍',
    site: '全站（含所有租戶）',
    tenant: '租戶',
    org: '組織',
    user: '使用者',
    allTenants: '全部租戶',
    allOrgs: '全部組織',
    tenantLocked: '本租戶',
    ownerPlaceholder: '輸入使用者名稱（owner_user）…',
    summarySite: '全站（所有租戶）',
    pickerTitle: '選擇看板範圍',
    pickerHint: '逐層選擇組織與使用者，確認後按所選範圍過濾看板資料。',
    ownerSearchPlaceholder: '搜尋使用者名稱 / 顯示名稱 / 信箱…',
    allUsers: '全部使用者',
    noOrgs: '該租戶下暫無組織',
    noUsers: '沒有符合的使用者',
    loadFailed: '清單載入失敗，可重試',
    scopeOrgLabel: '組織',
    scopeUserLabel: '使用者',
    backfill: '確認'
  },
  // 使用者級視圖操作條：「全量資訊」三入口。
  ownerBar: {
    target: '目標使用者',
    profile: '用量畫像',
    requests: '請求清單',
    config: '設定管理'
  },
  metric: {    totalCost: '總花費',    sessionCount: '會話數',
    taskCount: '任務數',
    rank: '目前排名',
    rankChange: '排名變動',
    internalCost: '內部成本（美元）',
    externalCost: '外部成本（積分）'
  },

  trend: {
    sessions: '會話趨勢',
    cost: '花費趨勢',    tasks: '任務趨勢',
    rank: '排名變動'
  },
  section: {    projects: '專案列表',
    tasks: '任務列表',
    models: '模型用量',
    apiKeys: 'API Key用量'
  },
  col: {
    rank: '名次',
    owner: '負責人',
    email: '電子郵件',
    project: '專案',
    task: '任務',
    agent: '智慧體',
    model: 'AI 模型',
    provider: '供應商',
    sessions: '會話數',
    projects: '專案數',
    tasks: '任務數',
    tokens: 'tokens',
    cost: '花費',
    requests: '請求數',
    modelsCount: "模型數",
    users: '使用人數',
    cacheRate: '快取命中率',
    avgDuration: '平均耗時',
    successRate: '成功率',
    lastActive: '最後活躍時間',
    latestTask: '最新任務',
    lastUsed: '最後使用',
    keyAlias: 'Key別名',
    keyID: 'Key ID',
    projectCount: '關聯專案數',
    topProject: '主要專案',
    avgResponseTime: '平均回應時間'
 },
  filter: {
    project: '依專案篩選',
    sortBy: '排序依據',
    order: '排序方式',
    apply: '套用篩選'
  },
  sort: {
    sessions: '會話數',
    tokens: 'tokens',
    cost: '花費',
    cacheRate: '快取命中率',
    successRate: '成功率',
    lastActive: '最後活躍時間',
    users: '使用人數',
    requests: '請求數',
    lastUsed: '最後使用'
  },
  order: {
    asc: '遞增',
    desc: '遞減'
  },
  unit: {
    seconds: '{value}秒',
    milliseconds: '{value}毫秒',
    percent: '{value} %',
    usd: '{value}美元',
    credits: '{value}積分'
  },
  costNote: 'USD 成本與積分分列。破折號表示該項缺少證據。',
  // ★ N9：外部成本為 0 時渲染「—」的原因（不是「測得為 0」）。
  externalCostNotCarried:
    '本檢視尚未單獨採集積分：積分寫入端尚未落地，這裡的「—」表示未採集，不是測得為 0。',
  state: {
    loading: '正在載入會話分析資料',
    loadingStats: '正在載入統計資料…',
    staleTitle: '彙總資料正在重新整理',
    staleReason:
      '彙總檢視的資料已超出新鮮度預算，伺服器已拒絕回傳過期數字。請稍後重試。'
  },
  empty: {
    noResultOverview:
      '這個區間內還沒有會話資料，請換一個統計區間再試試。',
    noResultUserRanking:
      '這個區間內還沒有人員產生過會話，請先換一個區間或清除專案篩選條件。',
    filteredUserRanking:
      '符合目前篩選條件的人員沒有會話紀錄，清除專案篩選條件可看到全部。',
    noResultUserDetail:
      '這位人員在所選區間內沒有會話紀錄，請換一個統計區間再試試。',
    noResultUserProjects:
      '這位人員在所選區間內沒有專案紀錄，請換一個統計區間再試試。',
    noResultProjectTasks:
      '這個專案在所選區間內沒有任務紀錄，請換一個統計區間再試試。',
    noResultAgentRanking:
      '這個區間內還沒有智慧體被使用過，請換一個統計區間再試試。',
    noResultModelRanking:
      '這個區間內還沒有模型被呼叫過，請換一個統計區間再試試。',
  noResultUserModels: '這位人員在所選區間內沒有模型用量記錄，換一個統計區間再看看。',
  noResultUserAPIKeys: '這位人員在所選區間內沒有 API Key 使用記錄，換一個統計區間再看看。'
  },
  error: {    userRankingFailed: '人員排行榜沒能載入出來，請重試',
    userDetailFailed: '人員詳細資料沒能載入出來，請重試',
    userProjectsFailed: '專案列表沒能載入出來，請重試',
    projectTasksFailed: '任務列表沒能載入出來，請重試',
    agentRankingFailed: '智慧體排行榜沒能載入出來，請重試',
    modelRankingFailed: '模型排名沒能載入出來，請重試',
  userModelsFailed: '模型用量沒能載入出來，請重試',
  userAPIKeysFailed: 'API Key 用量沒能載入出來，請重試'
  }
  }

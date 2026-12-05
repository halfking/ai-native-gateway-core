// sessionAnalytics.ts — セッション分析画面の文案。
export default {
  title: 'セッション分析',
  topUsersTitle: 'Top10 アクティブユーザー',
  nav: {    userRanking: 'ユーザーランキング',
    userDetail: 'ユーザー詳細',
    agentRanking: 'エージェントランキング',
    modelRanking: 'モデルランキング'
  },
  hint: {
    modelTrend: '使用量トレンドで同じ期間のこのモデルのリクエスト/トークン/コスト曲線を見る'
  },

  top5: {
    title: "Top5 ランキング（モデル / プロバイダー / ユーザー / タスク）",
    scopeNote: "上部の統計と同じ基準です：モデルとプロバイダーはリクエスト単位（リクエスト集計）、ユーザーとタスクはセッション単位（セッション集計）。2 つのグループは合算できません。",
    models: "Top5 モデル",
    providers: "Top5 プロバイダー",
    users: "Top5 ユーザー",
    tasks: "Top5 タスク"
  },

  range: {
    label: '集計期間',
    start: '開始日',
    end: '終了日',
    preset7: '直近 7 日間',
    preset30: '直近 30 日間'
  },
  action: {
    refresh: 'データを更新',
    retry: '再読み込み',
    reset: '絞り込みを解除',
    back: '人員ランキングへ戻る',
    viewDetail: '詳細を表示',
    viewAllUsers: 'すべてのユーザーを表示',
    viewAllModels: "すべてのモデルを表示"
  },
  // マルチレベルボード範囲セレクター（2026-12-02 ユーザー統合情報ラウンド）。
  // 统计面板口径披露（2026-12-03 审计收口轮）：org/user 两层 dashboard v2 暂不支持收窄。
  statsCaliber: {
    orgNotApplied: '統計パネルはまだ組織による絞り込みに対応していません（テナント/サイト全体の集計を表示）。Top5 カードは選択した組織で絞り込まれています。',
    userNotApplied: '統計パネルはまだユーザーによる絞り込みに対応していません（テナント/サイト全体の集計を表示）。Top5 カードは選択したユーザーで絞り込まれています。'
  },
  scope: {
    label: 'ボード範囲',
    site: 'サイト全体',
    tenant: 'テナント',
    org: '組織',
    user: 'ユーザー',
    allTenants: 'すべてのテナント',
    allOrgs: 'すべての組織',
    tenantLocked: '自テナント',
    ownerPlaceholder: 'ユーザー名（owner_user）を入力…',
    summarySite: 'サイト全体（全テナント）',
    pickerTitle: 'ボード範囲を選択',
    pickerHint: '組織とユーザーを段階的に選択し、確定後に選択範囲でボードを絞り込みます。',
    ownerSearchPlaceholder: 'ユーザー名 / 表示名 / メールで検索…',
    allUsers: 'すべてのユーザー',
    noOrgs: 'このテナントに組織がありません',
    noUsers: '一致するユーザーがいません',
    loadFailed: '一覧の読み込みに失敗しました。再試行できます',
    scopeOrgLabel: '組織',
    scopeUserLabel: 'ユーザー',
    backfill: '確定'
  },
  // ユーザーレベルビューのアクションバー：「全量情報」三入口。
  ownerBar: {
    target: '対象ユーザー',
    profile: '利用プロファイル',
    requests: 'リクエスト一覧',
    config: '設定管理'
  },
  metric: {    totalCost: '総コスト',    sessionCount: 'セッション数',
    taskCount: 'タスク数',
    rank: '現在の順位',
    rankChange: '順位の変動',
    internalCost: '内部コスト（USD）',
    externalCost: '外部コスト（クレジット）'
  },

  trend: {
    sessions: 'セッションの推移',
    cost: 'コストの推移',    tasks: 'タスクの推移',
    rank: '順位の変動'
  },
  section: {    projects: 'プロジェクト一覧',
    tasks: 'タスク一覧',
    models: 'モデル使用量',
    apiKeys: 'API Key使用量'
  },
  col: {
    rank: '順位',
    owner: '利用者',
    email: 'メールアドレス',
    project: 'プロジェクト',
    task: 'タスク',
    agent: 'エージェント',
    model: 'モデル',
    provider: 'プロバイダー',
    sessions: 'セッション数',
    projects: 'プロジェクト数',
    tasks: 'タスク数',
    tokens: 'tokens',
    cost: 'コスト',
    requests: 'リクエスト数',
    modelsCount: "モデル数",
    users: '利用人数',
    cacheRate: 'キャッシュヒット率',
    avgDuration: '平均期間',
    successRate: '成功率',
    lastActive: '最終利用日時',
    latestTask: '最新のタスク',
    lastUsed: '最終利用日',
    keyAlias: 'Keyエイリアス',
    keyID: 'Key ID',
    projectCount: 'プロジェクト数',
    topProject: '主要プロジェクト',
    avgResponseTime: '平均応答時間'
  },
  filter: {
    project: 'プロジェクトで絞り込み',
    sortBy: '並べ替えの基準',
    order: '並べ替えの方向',
    apply: 'フィルタを適用'
  },
  sort: {
    sessions: 'セッション数',
    tokens: 'tokens',
    cost: 'コスト',
    cacheRate: 'キャッシュヒット率',
    successRate: '成功率',
    lastActive: '最終利用日時',
    users: '利用人数',
    requests: 'リクエスト数',
    lastUsed: '最終利用日'
  },
  order: {
    asc: '昇順',
    desc: '降順'
  },
  unit: {
    seconds: '{value}秒',
    milliseconds: '{value}ミリ秒',
    percent: '{value} %',
    usd: '{value} USD',
    credits: '{value}クレジット'
  },
  costNote: 'USD 費用とクレジットは別々に表示されます。ダッシュは根拠データがない項目を示します。',
  // ★ N9：外部コストが 0 のとき「—」を出す理由（0 と測定されたわけではない）。
  externalCostNotCarried:
    'このビューは外部クレジットを個別に収集していません（クレジットの書き込み側が未実装）ため、「—」は未収集を意味し、0 と計測されたことではありません。',
  state: {
    loading: 'セッション分析データを読み込んでいます',
    loadingStats: '統計データを読み込み中…',
    staleTitle: '集計データを更新中です',
    staleReason:
      '集計ビューのデータが鮮度予算を超えたため、サーバーは古い数値を返すことを拒否しました。しばらくしてから再試行してください。'
  },
  empty: {
    noResultOverview:
      'この期間にはまだセッションデータがありません。別の集計期間でお試しください。',
    noResultUserRanking:
      'この期間にはまだセッションを行う人がいません。期間を変えるか、プロジェクトフィルターを解除してください。',
    filteredUserRanking:
      '現在の絞り込み条件に一致する人のセッション記録はありません。プロジェクトフィルターを解除すると全員を確認できます。',
    noResultUserDetail:
      'このユーザーは選択した期間にセッション記録がありません。別の集計期間でお試しください。',
    noResultUserProjects:
      'このユーザーは選択した期間にプロジェクト記録がありません。別の集計期間でお試しください。',
    noResultProjectTasks:
      'このプロジェクトは選択した期間にタスク記録がありません。別の集計期間でお試しください。',
    noResultAgentRanking:
      'この期間にはまだエージェントが一度も使われていません。別の集計期間でお試しください。',
    noResultModelRanking:
      'この期間にはまだモデルが一度も呼び出されていません。別の集計期間でお試しください。',
  noResultUserModels: 'この期間にはこの人のモデル使用記録がありません。別の期間をお試しください。',
  noResultUserAPIKeys: 'この期間にはこの人の API キー使用記録がありません。別の期間をお試しください。'
  },
  error: {    userRankingFailed: 'ユーザーランキングの読み込みに失敗しました。再試行してください。',
    userDetailFailed: 'ユーザー詳細の読み込みに失敗しました。再試行してください。',
    userProjectsFailed: 'プロジェクト一覧の読み込みに失敗しました。再試行してください。',
    projectTasksFailed: 'タスク一覧の読み込みに失敗しました。再試行してください。',
    agentRankingFailed: 'エージェントランキングの読み込みに失敗しました。再試行してください。',
    modelRankingFailed: 'モデルランキングの読み込みに失敗しました。再試行してください。',
  userModelsFailed: 'モデル使用量を読み込めませんでした。再試行してください。',
  userAPIKeysFailed: 'API キーの使用量を読み込めませんでした。再試行してください。'
  }
  }

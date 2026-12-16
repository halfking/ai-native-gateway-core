export default {
  orgUsersSubtitle: 'Organization users window quota',
  balance: 'Balance',
  limit: 'Limit',
  utilization: 'Utilization',

  title: 'ウィンドウクォータ管理',
  
  button: {
    config: 'クォータを設定',
    reset: 'リセット',
  },
  
  chart: {
    dailyCredits: '直近 7 日間の日別使用量',
    used: '使用済み',
    limit: 'クォータリミット',
    remaining: '残り',
    status: 'ステータス',
    utilization: '利用率',
    period: 'ウィンドウ期間',
    timeRemaining: '残り時間',
  },
  
  label: {
    tenant: 'テナント',
    limitCredits: 'クォータリミット（クレジット）',
    overagePolicy: '超過ポリシー',
    period: 'ウィンドウ期間',
    used: '使用済み',
  },
  
  placeholder: {
    limitCredits: 'クォータリミットを入力',
    overagePolicy: '超過ポリシーを選択',
  },
  
  policy: {
    bill: {
      label: '請求（サービス継続かつ請求）',
    },
    warn: {
      label: '警告（超過を許可ただし記録）',
    },
    block: {
      label: 'ブロック（リクエスト拒否）',
    },
  },
  
  status: {
    unlimited: '無制限',
    normal: '正常',
    nearLimit: 'リミット付近',
    overlimit: '超過',
  },
  
  text: {
    unlimited: '無制限',
    expired: '期限切れ',
    modified: '変更済み',
  },
  
  hint: {
    zeroUnlimited: '0に設定すると無制限',
  },
  
  unit: {
    credits: 'クレジット',
  },
  
  dialog: {
    confirmSave: 'ウィンドウクォータ設定を保存してもよろしいですか？',
    confirmCancel: '未保存の変更があります。キャンセルしてもよろしいですか？',
    confirmReset: 'デフォルト設定にリセットしてもよろしいですか？この操作は取り消せません。',
  },
  
  message: {
    saveSuccess: '保存されました',
    noChanges: '変更なし',
  },
  
  error: {
    tenantRequired: '先にテナントを選択してください',
    notTokenPlanMode: "現在のテナントはtoken_plan課金モードを有効にしていないため、ウィンドウクォータ機能を使用できません",
    saveFailed: '保存に失敗しました',
    invalidLimit: '{window} のクォータ上限は 0 以上である必要があります',
    invalidPolicy: '{window} の超過ポリシーが無効です。有効なポリシーを選択してください',
    notTokenPlanModeWithMode: '現在のテナントは {mode} 課金モードであり、ウィンドウクォータ機能を使用できません',
    usageLoadFailed: 'ウィンドウクォータの使用状況を読み込めませんでした。再試行してください。',
  },
  
  note: {
    configApplies: '設定は即座に有効になり、このテナントのAPIキーを使用するすべてのリクエストに影響します',
    overagePolicies: '超過ポリシーの説明：請求=請求し続行、警告=超過を許可し記録、ブロック=リクエスト拒否',
  },
  window: {
    fiveHour: '5時間ウィンドウ',
    weekly: '週間ウィンドウ',
    monthly: '月間ウィンドウ',
  },
};

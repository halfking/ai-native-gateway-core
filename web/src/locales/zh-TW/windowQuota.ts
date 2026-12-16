export default {
  orgUsersSubtitle: 'Organization users window quota',
  balance: 'Balance',
  limit: 'Limit',
  utilization: 'Utilization',

  title: '視窗配額管理',
  
  button: {
    config: '設定視窗額度',
    reset: '重置',
  },
  
  chart: {
    dailyCredits: '近 7 日每日用量',
    used: '已使用',
    limit: '配額上限',
    remaining: '剩餘配額',
    status: '狀態',
    utilization: '使用率',
    period: '視窗週期',
    timeRemaining: '剩餘時間',
  },
  
  label: {
    tenant: '租戶',
    limitCredits: '配額上限（credits）',
    overagePolicy: '超額策略',
    period: '視窗週期',
    used: '已使用',
  },
  
  placeholder: {
    limitCredits: '請輸入配額上限',
    overagePolicy: '請選擇超額策略',
  },
  
  policy: {
    bill: {
      label: '計費（繼續服務並計費）',
    },
    warn: {
      label: '警告（允許超額但記錄）',
    },
    block: {
      label: '阻斷（拒絕請求）',
    },
  },
  
  status: {
    unlimited: '無限制',
    normal: '正常',
    nearLimit: '接近上限',
    overlimit: '已超限',
  },
  
  text: {
    unlimited: '無限制',
    expired: '已過期',
    modified: '已修改',
  },
  
  hint: {
    zeroUnlimited: '設置為0表示不限制',
  },
  
  unit: {
    credits: 'credits',
  },
  
  dialog: {
    confirmSave: '確認保存視窗配額配置嗎？',
    confirmCancel: '有未保存的更改，確認取消嗎？',
    confirmReset: '確認重置為預設配置嗎？此操作無法撤銷。',
  },
  
  message: {
    saveSuccess: '保存成功',
    noChanges: '沒有修改',
  },
  
  error: {
    tenantRequired: '請先選擇租戶',
    notTokenPlanMode: "當前租戶未啟用 token_plan 計費模式，無法使用視窗配額功能",
    saveFailed: '保存失敗',
    invalidLimit: '{window} 的配額上限必須大於等於 0',
    invalidPolicy: '{window} 的超額策略無效，請選擇有效的策略',
    notTokenPlanModeWithMode: '目前租戶處於 {mode} 計費模式，無法使用視窗配額功能',
    usageLoadFailed: '視窗配額用量沒能載入出來，請重試。',
  },
  
  note: {
    configApplies: '配置立即生效，影響所有使用此租戶 API key 的請求',
    overagePolicies: '超額策略說明：bill=計費繼續服務，warn=允許超額但記錄，block=拒絕請求',
  },
  window: {
    fiveHour: '5小時視窗',
    weekly: '每週視窗',
    monthly: '每月視窗',
  },
};

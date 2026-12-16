export default {
  title: '窗口配额管理',
  orgUsersSubtitle: '组织用户窗口配额使用情况',
  balance: '余额',
  limit: '配额上限',
  utilization: '使用率',
  
  button: {
    config: '配置窗口额度',
    reset: '重置',
  },
  
  chart: {
    dailyCredits: '最近 7 天每日用量',
    used: '已使用',
    limit: '配额上限',
    remaining: '剩余配额',
    status: '状态',
    utilization: '使用率',
    period: '窗口周期',
    timeRemaining: '剩余时间',
  },
  
  label: {
    tenant: '租户',
    limitCredits: '配额上限（credits）',
    overagePolicy: '超额策略',
    period: '窗口周期',
    used: '已使用',
  },
  
  placeholder: {
    limitCredits: '请输入配额上限',
    overagePolicy: '请选择超额策略',
  },
  
 policy: {
    bill: {
      label: '计费（继续服务并计费）',
    },
    warn: {
      label: '警告（允许超额但记录）',
    },
    block: {
     label: '阻断（拒绝请求）',
    },
  },
  
  status: {
    unlimited: '无限制',
    normal:'正常',
    nearLimit: '接近上限',
    overlimit: '已超限',
  },
  
  text: {
    unlimited: '无限制',
    expired: '已过期',
modified: '已修改',
  },
  
  hint: {
    zeroUnlimited: '设置为0表示不限制',
 },
  
  unit: {
    credits: 'credits',
  },
  
  dialog: {
    confirmSave: '确认保存窗口配额配置吗？',
    confirmCancel: '有未保存的更改，确认取消吗？',
confirmReset: '确认重置为默认配置吗？此操作无法撤销。',
  },
  
  message: {
    saveSuccess: '保存成功',
    noChanges: '没有修改',
  },
  
  error: {
    tenantRequired: '请先选择租户',
    notTokenPlanMode: '当前租户未启用 token_plan 计费模式，无法使用窗口配额功能',
    saveFailed: '保存失败',
    invalidLimit: '{window} 的配额上限必须大于等于 0',
    invalidPolicy: '{window} 的超额策略无效，请选择有效的策略',
    notTokenPlanModeWithMode: '当前租户处于 {mode} 计费模式，无法使用窗口配额功能',
    usageLoadFailed: '窗口配额用量没能加载出来，请重试。',
  },
  
  note: {
    configApplies: '配置立即生效，影响所有使用此租户 API key 的请求',
    overagePolicies: '超额策略说明：bill=计费继续服务，warn=允许超额但记录，block=拒绝请求',
  },
  window: {
    fiveHour: '5小时窗口',
    weekly: '周窗口',
    monthly: '月窗口',
  },
};

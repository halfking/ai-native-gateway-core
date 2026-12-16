export default {
  title: 'Window Quota Management',
  orgUsersSubtitle: 'Window quota usage for organization users',
  balance: 'Balance',
  limit: 'Quota Limit',
  utilization: 'Utilization',
  
  button: {
    config: 'Configure Quotas',
    reset: 'Reset',
  },
  
  chart: {
    dailyCredits: 'Last 7 Days Daily Usage',
    used: 'Used',
    limit: 'Quota Limit',
    remaining: 'Remaining',
    status: 'Status',
    utilization: 'Utilization',
    period: 'Window Period',
    timeRemaining: 'Time Remaining',
  },
  
  label: {
    tenant: 'Tenant',
    limitCredits: 'Quota Limit (credits)',
    overagePolicy: 'Overage Policy',
    period: 'Window Period',
    used: 'Used',
  },
  
  placeholder: {
    limitCredits: 'Enter quota limit',
    overagePolicy: 'Select overage policy',
  },
  
  policy: {
    bill: {
      label: 'Bill (continue service and charge)',
    },
    warn: {
      label: 'Warn (allow overage but record)',
    },
    block: {
      label: 'Block (reject requests)',
    },
  },
  
  status: {
    unlimited: 'Unlimited',
    normal: 'Normal',
    nearLimit: 'Near Limit',
    overlimit: 'Over Limit',
  },
  
  text: {
    unlimited: 'Unlimited',
    expired: 'Expired',
    modified: 'Modified',
  },
  
  hint: {
    zeroUnlimited: 'Set to 0 for unlimited',
  },
  
  unit: {
    credits: 'credits',
  },
  
  dialog: {
    confirmSave: 'Confirm to save window quota configuration?',
    confirmCancel: 'You have unsaved changes. Confirm to cancel?',
    confirmReset: 'Confirm to reset to default configuration? This action cannot be undone.',
  },
  
  message: {
    saveSuccess: 'Saved successfully',
    noChanges: 'No changes made',
  },
  
  error: {
    tenantRequired: 'Select a tenant first',
    notTokenPlanMode: 'The current tenant has not enabled token_plan billing mode and cannot use window quota features',
    saveFailed: 'Failed to save',
    invalidLimit: 'The {window} quota limit must be greater than or equal to 0',
    invalidPolicy: 'The {window} overage policy is invalid, please select a valid policy',
    notTokenPlanModeWithMode: 'The current tenant is in {mode} billing mode and cannot use window quota features',
    usageLoadFailed: 'The window quota usage could not be loaded. Please retry.',
  },
  
  note: {
    configApplies: 'Configuration takes effect immediately, affecting all requests using this tenant\'s API keys',
    overagePolicies: 'Overage policy description: bill=bill and continue service, warn=allow overage but record, block=reject requests',
  },
  window: {
    fiveHour: '5-Hour Window',
    weekly: 'Weekly Window',
    monthly: 'Monthly Window',
  },
};

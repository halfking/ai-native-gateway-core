// Chinese (Traditional) locale for TenantModelPolicyPanel
export default {
  title: '模型管控',
  hint: '在此配置的模型將被該租戶下的所有 API key 拒絕（403 model_forbidden）。空表 = 該租戶無限制（預設）。model="auto" 路徑不納入管控。',
  showDeleted: '顯示已刪除',
  addButton: '+ 新增禁用模型',
  loading: '載入中…',

  table: {
    canonicalName: 'canonical_name',
    reason: 'reason',
    createdBy: 'created_by',
    createdAt: 'created_at',
    deletedAt: 'deleted_at',
    actions: '操作',
  },

  actions: {
    softDelete: '軟刪除',
    restore: '復原',
  },

  empty: '無策略（預設所有模型允許）',

  audit: {
    title: '稽核日誌',
    recent: '最近 {count} 條',
    headers: {
      ts: 'ts',
      action: 'action',
      canonicalName: 'canonical_name',
      actor: 'actor',
      reason: 'reason',
    },
    actionLabels: {
      insert: '建立',
      update: '修改',
      delete: '軟刪除',
      undelete: '復原',
    },
  },

  dialog: {
    title: '新增禁用模型',
    hint: '從模型目錄多選批次新增；目錄裡沒有的模型可在下方手動輸入 canonical_name（必須匹配 models_canonical 表）。',
    pickModels: '選擇模型',
    pickPlaceholder: '點此從模型目錄選擇（可多選）…',
    pickTitle: '選擇要禁用的模型',
    pickedCount: '已選 {count} 個待新增',
    pickedAllCovered: '所選模型均已在管控中，不會重複新增',
    canonicalName: '手動輸入',
    canonicalNamePlaceholder: '例如 minimax-m3',
    checkButton: '校驗',
    checkSuccess: '✓ 找到於 models_canonical（family={family}, modality={modality}）',
    checkWarning: '⚠ 該 canonical_name 不在 models_canonical（仍允許寫入，防禦性管控）',
    reason: 'reason',
    reasonPlaceholder: '可選，例如 成本控制',
    cancel: '取消',
    submit: '送出',
    submitting: '送出中…',
  },

  confirm: {
    softDelete: '確認軟刪除策略 {name}？(可復原)',
    batchDeleteCount: '已選 {count} 個模型',
  },

  batch: {
    selectedCount: '已選 {count} 條策略',
    deleteSelected: '批次刪除所選',
    clearSelection: '取消選擇',
    selectAll: '全選（不含已刪除）',
    deleting: '刪除中…',
  },

  error: {
    loadFailed: '租戶模型策略沒能載入出來，請重試',
    checkFailed: '校驗沒能完成，請重試',
    canonicalNameRequired: '請先在上方選擇模型，或手動輸入 canonical_name',
    createFailed: '租戶模型策略沒能建立起來，請重試',
    deleteFailed: '租戶模型策略沒能刪除，請重試',
    restoreFailed: '租戶模型策略沒能復原，請重試',
    batchPartialFailed: '部分操作失敗：{detail}',
  },
}

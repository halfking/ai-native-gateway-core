// Chinese (Traditional) locale for SubjectModelPolicyPanel (org/user 級模型管控)
export default {
  title: '模型管控',
  scopeOrg: '組織',
  scopeUser: '使用者',
  hint: '組織級策略作用於該組織全部成員；使用者級策略僅作用於該使用者。mode=deny 黑名單（僅禁列出的模型）、mode=allow 白名單（僅放行列出的模型，空表=全放行）。',
  showDeleted: '顯示已刪除',
  addButton: '+ 新增管控模型',
  loading: '載入中…',

  table: {
    canonicalName: 'canonical_name',
    mode: 'mode',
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

  batch: {
    selectedCount: '已選 {count} 條策略',
    deleteSelected: '批次刪除所選',
    clearSelection: '取消選擇',
    selectAll: '全選（不含已刪除）',
    deleting: '刪除中…',
  },

  dialog: {
    title: '新增管控模型',
    hint: '從模型目錄多選批次新增；目錄裡沒有的模型可在下方手動輸入 canonical_name。',
    pickModels: '選擇模型',
    pickPlaceholder: '點此從模型目錄選擇（可多選）…',
    pickTitle: '選擇要管控的模型',
    pickedCount: '已選 {count} 個待新增',
    pickedAllCovered: '所選模型均已在管控中，不會重複新增',
    mode: '管控模式',
    modeDenyHint: 'deny=黑名單：僅拒絕列出的模型',
    modeAllowHint: 'allow=白名單：僅允許列出的模型（空表=全放行）',
    canonicalName: '手動輸入',
    canonicalNamePlaceholder: '例如 minimax-m3',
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

  error: {
    loadFailed: '模型策略沒能載入出來，請重試',
    canonicalNameRequired: '請先在上方選擇模型，或手動輸入 canonical_name',
    createFailed: '模型策略沒能建立起來，請重試',
    deleteFailed: '模型策略沒能刪除，請重試',
    restoreFailed: '模型策略沒能復原，請重試',
    batchPartialFailed: '部分操作失敗：{detail}',
  },
}

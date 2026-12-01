// Chinese (Simplified) locale for SubjectModelPolicyPanel (org/user 级模型管控)
export default {
  title: '模型管控',
  scopeOrg: '组织',
  scopeUser: '用户',
  hint: '组织级策略作用于该组织全部成员；用户级策略仅作用于该用户。mode=deny 黑名单（仅禁列出的模型）、mode=allow 白名单（仅放行列出的模型，空表=全放行）。',
  showDeleted: '显示已删除',
  addButton: '+ 添加管控模型',
  loading: '加载中…',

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
    softDelete: '软删除',
    restore: '恢复',
  },

  empty: '无策略（默认所有模型允许）',

  batch: {
    selectedCount: '已选 {count} 条策略',
    deleteSelected: '批量删除所选',
    clearSelection: '取消选择',
    selectAll: '全选（不含已删除）',
    deleting: '删除中…',
  },

  dialog: {
    title: '添加管控模型',
    hint: '从模型目录多选批量添加；目录里没有的模型可在下方手动输入 canonical_name。',
    pickModels: '选择模型',
    pickPlaceholder: '点此从模型目录选择（可多选）…',
    pickTitle: '选择要管控的模型',
    pickedCount: '已选 {count} 个待添加',
    pickedAllCovered: '所选模型均已在管控中，不会重复添加',
    mode: '管控模式',
    modeDenyHint: 'deny=黑名单：仅拒绝列出的模型',
    modeAllowHint: 'allow=白名单：仅允许列出的模型（空表=全放行）',
    canonicalName: '手动输入',
    canonicalNamePlaceholder: '例如 minimax-m3',
    reason: 'reason',
    reasonPlaceholder: '可选，例如 成本控制',
    cancel: '取消',
    submit: '提交',
    submitting: '提交中…',
  },

  confirm: {
    softDelete: '确认软删除策略 {name}？(可恢复)',
    batchDeleteCount: '已选 {count} 个模型',
  },

  error: {
    loadFailed: '模型策略没能加载出来，请重试',
    canonicalNameRequired: '请先在上方选择模型，或手动输入 canonical_name',
    createFailed: '模型策略没能创建出来，请重试',
    deleteFailed: '模型策略没能删除，请重试',
    restoreFailed: '模型策略没能恢复，请重试',
    batchPartialFailed: '部分操作失败：{detail}',
  },
}

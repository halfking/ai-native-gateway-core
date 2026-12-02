// Chinese (Simplified) locale for TenantModelPolicyPanel
export default {
  title: '模型管控',
  hint: '在此配置的模型将被该租户下的所有 API key 拒绝（403 model_forbidden）。空表 = 该租户无限制（默认）。model="auto" 路径不纳入管控。',
  showDeleted: '显示已删除',
  addButton: '+ 添加禁用模型',
  loading: '加载中…',

  table: {
    canonicalName: 'canonical_name',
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

  audit: {
    title: '审计日志',
    recent: '最近 {count} 条',
    headers: {
      ts: 'ts',
      action: 'action',
      canonicalName: 'canonical_name',
      actor: 'actor',
      reason: 'reason',
    },
    actionLabels: {
      insert: '创建',
      update: '修改',
      delete: '软删除',
      undelete: '恢复',
    },
  },

  dialog: {
    title: '添加禁用模型',
    hint: '从模型目录多选批量添加；目录里没有的模型可在下方手动输入 canonical_name（必须匹配 models_canonical 表）。',
    pickModels: '选择模型',
    pickPlaceholder: '点此从模型目录选择（可多选）…',
    pickTitle: '选择要禁用的模型',
    pickedCount: '已选 {count} 个待添加',
    pickedAllCovered: '所选模型均已在管控中，不会重复添加',
    canonicalName: '手动输入',
    canonicalNamePlaceholder: '例如 minimax-m3',
    checkButton: '校验',
    checkSuccess: '✓ 找到于 models_canonical（family={family}, modality={modality}）',
    checkWarning: '⚠ 该 canonical_name 不在 models_canonical（仍允许写入，防御性管控）',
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

  batch: {
    selectedCount: '已选 {count} 条策略',
    deleteSelected: '批量删除所选',
    clearSelection: '取消选择',
    selectAll: '全选（不含已删除）',
    deleting: '删除中…',
  },

  error: {
    loadFailed: '租户模型策略没能加载出来，请重试',
    checkFailed: '校验没能完成，请重试',
    canonicalNameRequired: '请先在上方选择模型，或手动输入 canonical_name',
    createFailed: '租户模型策略没能创建出来，请重试',
    deleteFailed: '租户模型策略没能删除，请重试',
    restoreFailed: '租户模型策略没能恢复，请重试',
    batchPartialFailed: '部分操作失败：{detail}',
  },
}

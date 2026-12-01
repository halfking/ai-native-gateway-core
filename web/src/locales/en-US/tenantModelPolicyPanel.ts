// English locale for TenantModelPolicyPanel
export default {
  title: 'Model Access Control',
  hint: 'Models configured here will be denied for all API keys under this tenant (403 model_forbidden). Empty table = no restrictions for this tenant (default). model="auto" path is not subject to access control.',
  showDeleted: 'Show Deleted',
  addButton: '+ Add Denied Model',
  loading: 'Loading…',

  table: {
    canonicalName: 'canonical_name',
    reason: 'reason',
    createdBy: 'created_by',
    createdAt: 'created_at',
    deletedAt: 'deleted_at',
    actions: 'Actions',
  },

  actions: {
    softDelete: 'Soft Delete',
    restore: 'Restore',
  },

  empty: 'No policies (all models allowed by default)',

  audit: {
    title: 'Audit Log',
    recent: 'Recent {count} entries',
    headers: {
      ts: 'ts',
      action: 'action',
      canonicalName: 'canonical_name',
      actor: 'actor',
      reason: 'reason',
    },
    actionLabels: {
      insert: 'Create',
      update: 'Update',
      delete: 'Soft Delete',
      undelete: 'Restore',
    },
  },

  dialog: {
    title: 'Add Denied Model',
    hint: 'Pick multiple models from the catalog for batch add; models not in the catalog can be entered manually below (must match models_canonical table).',
    pickModels: 'Select Models',
    pickPlaceholder: 'Click to pick from the model catalog (multi-select)…',
    pickTitle: 'Select Models to Deny',
    pickedCount: '{count} selected to add',
    pickedAllCovered: 'All picked models are already covered — nothing new to add',
    canonicalName: 'Manual Entry',
    canonicalNamePlaceholder: 'e.g. minimax-m3',
    checkButton: 'Validate',
    checkSuccess: '✓ Found in models_canonical (family={family}, modality={modality})',
    checkWarning: '⚠ This canonical_name is not in models_canonical (write still allowed, defensive control)',
    reason: 'reason',
    reasonPlaceholder: 'Optional, e.g. cost control',
    cancel: 'Cancel',
    submit: 'Submit',
    submitting: 'Submitting…',
  },

  confirm: {
    softDelete: 'Confirm soft delete policy {name}? (Recoverable)',
    batchDeleteCount: '{count} models selected',
  },

  batch: {
    selectedCount: '{count} policies selected',
    deleteSelected: 'Delete Selected',
    clearSelection: 'Clear Selection',
    selectAll: 'Select all (excludes deleted)',
    deleting: 'Deleting…',
  },

  error: {
    loadFailed: 'The tenant model policy could not be loaded. Please retry.',
    checkFailed: 'The validation could not be completed. Please retry.',
    canonicalNameRequired: 'Pick a model above, or enter a canonical_name manually',
    createFailed: 'The tenant model policy could not be created. Please retry.',
    deleteFailed: 'The tenant model policy could not be deleted. Please retry.',
    restoreFailed: 'The tenant model policy could not be restored. Please retry.',
    batchPartialFailed: 'Some operations failed: {detail}',
  },
}

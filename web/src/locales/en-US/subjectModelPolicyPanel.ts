// English locale for SubjectModelPolicyPanel (org/user model access control)
export default {
  title: 'Model Access Control',
  scopeOrg: 'Org',
  scopeUser: 'User',
  hint: 'Org-level policies apply to all members of the org; user-level policies apply only to this user. mode=deny blacklist (deny only the listed models); mode=allow whitelist (allow only the listed models, empty list = allow all).',
  showDeleted: 'Show Deleted',
  addButton: '+ Add Controlled Model',
  loading: 'Loading…',

  table: {
    canonicalName: 'canonical_name',
    mode: 'mode',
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

  batch: {
    selectedCount: '{count} policies selected',
    deleteSelected: 'Delete Selected',
    clearSelection: 'Clear Selection',
    selectAll: 'Select all (excludes deleted)',
    deleting: 'Deleting…',
  },

  dialog: {
    title: 'Add Controlled Model',
    hint: 'Pick multiple models from the catalog for batch add; models not in the catalog can be entered manually below.',
    pickModels: 'Select Models',
    pickPlaceholder: 'Click to pick from the model catalog (multi-select)…',
    pickTitle: 'Select Models to Control',
    pickedCount: '{count} selected to add',
    pickedAllCovered: 'All picked models are already covered — nothing new to add',
    mode: 'Policy Mode',
    modeDenyHint: 'deny=blacklist: only the listed models are denied',
    modeAllowHint: 'allow=whitelist: only the listed models are allowed (empty list = allow all)',
    canonicalName: 'Manual Entry',
    canonicalNamePlaceholder: 'e.g. minimax-m3',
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

  error: {
    loadFailed: 'The model policies could not be loaded. Please retry.',
    canonicalNameRequired: 'Pick a model above, or enter a canonical_name manually',
    createFailed: 'The model policy could not be created. Please retry.',
    deleteFailed: 'The model policy could not be deleted. Please retry.',
    restoreFailed: 'The model policy could not be restored. Please retry.',
    batchPartialFailed: 'Some operations failed: {detail}',
  },
}

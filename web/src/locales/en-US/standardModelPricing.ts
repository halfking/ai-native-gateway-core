// standardModelPricing.ts — Standard model pricing page (StandardModelPricingView) copy.
// Namespaces: page / desc / settings / table / editModal / status / feedback.
// Technical terms kept untranslated: canonical_name, credits_per_1m_in/out/cache_in/cache_out, cents_per_credit, global_discount, CNY/USD.
// 2026-11-19: Added globalModelFilter (global multi-model filter).
export default {
  page: {
    title: 'Standard model pricing - {name}',
    refresh: 'Refresh',
    refreshLoading: 'Loading…'
  },
  desc: '<strong>One row per canonical model</strong>. Users only need to know how much a model costs, not which vendor backs it. The global base × discount applies to <strong>non-manual</strong> dimensions; manual fields are unaffected. Multimodal models (vision / audio / video) are billed per their dedicated token rate.',
  globalModelFilter: {
    title: 'Global model filter - {name}',
    label: 'Search standard models',
    placeholder: 'Select models (multi-select supported)…'
  },
  settings: {
    title: 'Pricing settings - {name}',
    inputToken: 'Input tokens',
    outputToken: 'Output tokens',
    cacheReadToken: 'Cache read tokens',
    cacheWriteToken: 'Cache write tokens',
    discount: 'Global discount',
    discountHint: 'Applied uniformly to all non-manual dimensions',
    centsPerCredit: 'Credit unit price (cents/credit)',
    currencyDisplay: 'Display currency',
    save: 'Save global settings',
    saving: 'Saving…',
    effective: 'Effective ≈ {value} (incl. discount)'
  },
  filter: {
    summary: 'Manual {custom}: Global {defaults} / {total}',
    allVendors: 'All vendors',
    allModes: 'All pricing',
    allPlatforms: 'All platforms',
    count: '{count} models',
    vendorLabel: 'Vendor',
    modeLabel: 'Pricing mode',
    platformLabel: 'Platform',
    selectedModels: 'Selected models'
  },
  table: {
    colModel: 'Model',
    colModality: 'Modality',
    colStatus: 'Status',
    edit: 'Pricing',
    reset: 'Reset',
    empty: 'No data',
    statusDefault: 'Global',
    statusFullCustom: 'Fully manual',
    statusPartialCustom: '{n}/7 manual',
    manualTagTitle: 'Manual pricing',
    manualTag: 'M',
    modalityText: 'Text',
    modalityVision: 'Vision',
    modalityAudio: 'Audio',
    modalityVideo: 'Video',
    modalityMultimodal: 'Multimodal',
    modalityEmbedding: 'Embedding',
    modalityOther: 'Other',
    hasMultimodal: 'Has manual multimodal pricing'
  },
  editModal: {
    title: 'Edit pricing - {name}',
    copyPrice: 'Copy prices',
    paste: 'Paste',
    expand: 'Expand',
    collapse: 'Collapse',
    hint: 'Tick "Manual" and fill in credits; unticked dimensions continue to follow global base × discount.',
    fieldSuffix: ': manual pricing',
    resetBase: 'Reset to base',
    globalApprox: 'Global ≈ {value}',
    save: 'Save',
    saving: 'Saving…',
    fillGlobal: 'Fill current global',
    cancel: 'Cancel',
    resetConfirm: 'Reset all dimensions of {name} to global base?',
    sectionText: 'Text-token dimensions',
    sectionMultimodal: 'Multimodal-token dimensions (vision / audio / video)'
  },
  field: {
    image: 'Vision',
    audio: 'Audio',
    video: 'Video'
  },
  batch: {
    selected: '{n} selected',
    paste: 'Paste to selected',
    price: 'Batch pricing',
    resetAll: 'Reset all to global',
    resetAllConfirm: 'Reset all manual pricing of {n} models to global base?',
    fillGlobal: 'Fill current global',
    fillGlobalConfirm: 'Write current global base × discount to {n} models (keep manual flags)?',
    msgPasted: 'Updated {n} models',
    msgReset: 'Reset {n} models',
    msgFilled: 'Filled {n} models',
    msgFailed: 'The bulk operation could not be completed. Please retry.'
  },

  market: {    },

  history: {
    open: 'Open',
    title: 'History - {name}',
    empty: 'No history',
    changesTitle: "Pricing changes",
    openChanges: "Pricing changes",
    current: "current",
    until: "until {time}",
    mode: "Billing mode",
    source: "Source",
    modePayAsYouGo: "Pay-as-you-go",
    modeTokenPlan: "Token plan",
    modeBooster: "Booster pack"
  },

  // 扁平键（供 Vue 组件直接使用）
  defaultOnly: 'Global base only',
  customOnly: 'Has manual pricing',
  partialOnly: 'Partially manual',
  otherVendor: 'Other',
  loadFailed: 'The standard model pricing could not be loaded. Please retry.',
  saved: 'Global base saved (only affects non-manual dimensions)',
  saveFailed: 'The standard model pricing could not be saved. Please retry.',
  needOneManual: 'Please tick at least one "manual pricing" dimension',
  resetFailed: 'The standard model pricing could not be restored. Please retry.',
  input: 'Input',
  output: 'Output',
  cacheRead: 'Cache read',
  cacheWrite: 'Cache write'
  }

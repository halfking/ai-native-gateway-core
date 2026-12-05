// standardModelPricing.ts — 标准模型定价管理页 (StandardModelPricingView) 文案。
// 命名空间：page / desc / settings / table / editModal / status / feedback。
// 技术术语保持不译：canonical_name、credits_per_1m_in/out/cache_in/cache_out、cents_per_credit、global_discount、CNY/USD。
// 2026-11-19：新增 globalModelFilter（全局模型多选过滤器）。
export default {
  page: {
    title: '标准模型定价 - {name}',
    refresh: '刷新',
    refreshLoading: '加载中…'
  },
  desc: '<strong>每个标准模型一行</strong>。用户只需知道用这个模型需要花多少成本，无需关心供应商。全局基准 × 折扣系数应用于<strong>未手工定价</strong>的维度；已勾选「手工」的字段不受全局变更影响。多模态模型（vision / audio / video）的 token 单独按其专属费率计费。',
  globalModelFilter: {
    title: '全局模型过滤 - {name}',
    label: '搜索标准模型',
    placeholder: '选择模型（支持多选）…'
  },
  settings: {
    title: '定价设置 - {name}',
    inputToken: '输入 Token',
    outputToken: '输出 Token',
    cacheReadToken: '缓存读 Token',
    cacheWriteToken: '缓存写 Token',
    discount: '整体折扣',
    discountHint: '对所有非手工维度统一打折',
    centsPerCredit: '积分单价（分/积分）',
    currencyDisplay: '展示币种',
    save: '保存全局设置',
    saving: '保存中…',
    effective: '生效 ≈ {value}（含折扣）'
  },
  filter: {
    summary: '手工 {custom}：全局 {defaults} / {total}',
    allVendors: '全部厂商',
    allModes: '全部定价',
    allPlatforms: '全部平台',
    count: '共 {count} 个模型',
    vendorLabel: '厂商',
    modeLabel: '定价模式',
    platformLabel: '平台',
    selectedModels: '已选择的模型'
  },
  table: {
    colModel: '模型',
    colModality: '模态',
    colStatus: '状态',
    edit: '定价',
    reset: '恢复',
    empty: '暂无数据',
    statusDefault: '全局',
    statusFullCustom: '全手工',
    statusPartialCustom: '{n}/7 手工',
    manualTagTitle: '手工定价',
    manualTag: '手',
    modalityText: '文本',
    modalityVision: '视觉',
    modalityAudio: '音频',
    modalityVideo: '视频',
    modalityMultimodal: '多模态',
    modalityEmbedding: '向量',
    modalityOther: '其他',
    hasMultimodal: '含多模态定价'
  },
  editModal: {
    title: '编辑定价 - {name}',
    copyPrice: '复制价格',
    paste: '粘贴',
    expand: '展开',
    collapse: '收起',
    hint: '勾选「手工」并填写积分；未勾选维度继续跟随全局基准 × 折扣。',
    fieldSuffix: '：手工定价',
    resetBase: '恢复基准',
    globalApprox: '全局 ≈ {value}',
    save: '保存',
    saving: '保存中…',
    fillGlobal: '填入当前全局',
    cancel: '取消',
    resetConfirm: '恢复 {name} 全部维度为全局基准？',
    sectionText: '文本 Token 维度',
    sectionMultimodal: '多模态 Token 维度（视觉 / 音频 / 视频）'
  },
  field: {
    image: '视觉',
    audio: '音频',
    video: '视频'
  },
  batch: {
    selected: '已选 {n} 项',
    paste: '粘贴到所选',
    price: '批量定价',
    resetAll: '全部恢复全局',
    resetAllConfirm: '将 {n} 个模型的全部手工定价恢复为全局基准？',
    fillGlobal: '填入当前全局',
    fillGlobalConfirm: '把当前全局基准 × 折扣写入 {n} 个模型（保留手工标志）？',
    msgPasted: '已更新 {n} 个模型',
    msgReset: '已恢复 {n} 个模型',
    msgFilled: '已写入 {n} 个模型',
    msgFailed: '批量操作没能完成，请重试'
  },

  market: {    },

  history: {
    open: '打开',
    title: '历史记录 - {name}',
    empty: '暂无历史',
    changesTitle: "订价变化",
    openChanges: "订价变化",
    current: "现行",
    until: "至 {time}",
    mode: "计费模式",
    source: "来源",
    modePayAsYouGo: "按量",
    modeTokenPlan: "Token 套餐",
    modeBooster: "加油包"
  },

  // 扁平键（供 Vue 组件直接使用）
  defaultOnly: '仅全局基准',
  customOnly: '含手工定价',
  partialOnly: '部分手工',
  otherVendor: '其他',
  loadFailed: '标准模型定价没能加载出来，请重试',
  saved: '全局基准已保存（仅影响未手工定价的维度）',
  saveFailed: '标准模型定价没能保存，请重试',
  needOneManual: '请至少勾选一个「手工定价」维度',
  resetFailed: '标准模型定价没能恢复，请重试',
  input: '输入',
  output: '输出',
  cacheRead: '缓存读',
  cacheWrite: '缓存写'
  }

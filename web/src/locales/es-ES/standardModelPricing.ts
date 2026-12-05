// Auto-translated draft (es-ES) · 2026-07-02 · please review
// standardModelPricing.ts — Precios de modelos estándar.
export default {
  page: {
    title: 'Fijación de precios de modelo estándar - {name}',
    refresh: 'Actualizar',
    refreshLoading: 'Cargando…'
  },
  // ★ D23（2026-11-19 审计轮）：上游 797b42067 引入 globalModelFilter 时
  //   只在 en-US / zh-CN 落了值，其余 6 个语种缺失 ⇒ key-parity 门报
  //   「hard gate violations」。此处按 en-US / zh-CN 的语义补齐。
  globalModelFilter: {
    title: 'Filtro global de modelos - {name}',
    label: 'Buscar modelos estándar',
    placeholder: 'Seleccionar modelos (admite selección múltiple)…'
  },
  desc: 'Precios de venta del lado del inquilino (créditos / 1M tokens). La base global × descuento se aplica a las dimensiones <strong>no manuales</strong>; los campos manuales no se ven afectados por cambios globales.',
  settings: {
    title: 'Configuración de precios - {name}',
    inputToken: 'Tokens de entrada',
    outputToken: 'Tokens de salida',
    cacheReadToken: 'Tokens de lectura de caché',
    cacheWriteToken: 'Tokens de escritura de caché',
    discount: 'Descuento global',
    discountHint: 'Aplicado uniformemente a todas las dimensiones no manuales',
    centsPerCredit: 'Precio unitario del crédito (céntimos/crédito)',
    currencyDisplay: 'Moneda mostrada',
    save: 'Guardar ajustes globales',
    saving: 'Guardando…',
    effective: 'Efectivo ≈ {value} (incl. descuento)'
  },
  filter: {
    summary: 'Manual {custom}: Global {defaults} / {total}',
    allVendors: 'Todos los proveedores',
    allModes: 'Todos los precios',
    allPlatforms: 'Todas las plataformas',
    platformLabel: 'Plataforma',
    count: '{count} modelos',
    vendorLabel: 'Proveedor',
    modeLabel: 'Modo de precios',
    selectedModels: 'Modelos seleccionados'
  },
  table: {
    colModel: 'Modelo',
    colStatus: 'Estado',
    edit: 'Precio',
    reset: 'Restablecer',
    empty: 'Sin datos',
    statusDefault: 'Global',
    statusFullCustom: 'Totalmente manual',
    statusPartialCustom: '{n}/4 manual',
    manualTagTitle: 'Precio manual',
    manualTag: 'M',
    colModality: "Modalidad",
    modalityText: 'Text',
    modalityVision: "Imágenes",
    modalityAudio: 'Audio',
    modalityVideo: 'Video',
    modalityMultimodal: 'Multimodal',
    modalityEmbedding: 'Incrustación',
    modalityOther: 'Otros',
    hasMultimodal: 'Tiene fijación de precios multimodal manual'
  },
  editModal: {
    title: 'Editar precio - {name}',
    copyPrice: 'Copiar precios',
    paste: 'Pegar',
    expand: 'Expandir',
    collapse: 'Contraer',
    hint: 'Marque "Manual" e introduzca los créditos; las dimensiones no marcadas siguen la base global × descuento.',
    fieldSuffix: ': precio manual',
    resetBase: 'Restablecer a la base',
    globalApprox: 'Global ≈ {value}',
    save: 'Guardar',
    saving: 'Guardando…',
    fillGlobal: "Aplicar los valores globales actuales",
    cancel: 'Cancelar',
    resetConfirm: '¿Restablecertodas las dimensiones de {name} a la base global?',
    sectionText: "Dimensiones de tokens de texto",
    sectionMultimodal: 'Dimensiones de tokens multimodales (visión / audio / vídeo)'
  },
  field: {

    image: 'Vision',

    audio: 'Audio',

    video: 'Video'
  },

  market: {    },

  history: {
    open: 'Abrir',
    title: 'Historial - {name}',
    empty: 'Sin historial',
    changesTitle: "Cambios de precios",
    openChanges: "Cambios de precios",
    current: "actual",
    until: "hasta {time}",
    mode: "Modo de facturación",
    source: "Fuente",
    modePayAsYouGo: "Pago por uso",
    modeTokenPlan: "Plan de tokens",
    modeBooster: "Paquete extra"
  },

  // 扁平键（供 Vue 组件直接使用）
  defaultOnly: 'Solo base global',
  customOnly: 'Con precio manual',
  partialOnly: 'Parcialmente manual',
  otherVendor: 'Otros',
  loadFailed: 'No se pudo cargar los precios de los modelos estándar. Vuelva a intentarlo.',
  saved: 'Base global guardada (solo afecta a las dimensiones sin precio manual)',
  saveFailed: 'No se pudieron guardar los precios de los modelos estándar. Vuelva a intentarlo.',
  needOneManual: 'Marque al menos una dimensión de «precio manual»',
  resetFailed: 'No se pudieron restablecer los precios de los modelos estándar. Vuelva a intentarlo.',
  input: 'Entrada',
  output: 'Salida',
  cacheRead: 'Lectura de caché',
  cacheWrite: 'Escritura de caché',

  batch: {
    selected: '{n} seleccionados',
    paste: 'Pegar en los seleccionados',
    price: 'Precios por lotes',
    resetAll: 'Restablecer todo a global',
    resetAllConfirm: '¿Restablecer todo el precio manual de {n} modelos a la base global?',
    fillGlobalConfirm: '¿Escribir la base global actual × descuento en {n} modelos (conservando las marcas manuales)?',
    msgPasted: '{n} modelos actualizados',
    msgReset: '{n} modelos restablecidos',
    msgFilled: '{n} modelos escritos',
    msgFailed: 'No se pudo completar la operación por lotes. Vuelva a intentarlo.',

    fillGlobal: "Aplicar los valores globales actuales"
  }
  }

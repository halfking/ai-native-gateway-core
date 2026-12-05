// sessionAnalytics.ts — Textos del análisis de sesiones (es-ES).
export default {
  title: 'Análisis de sesiones',
  topUsersTitle: 'Top 10 Usuarios Activos',
  nav: {    userRanking: 'Clasificación de personas',
    userDetail: 'Detalle de la persona',
    agentRanking: 'Clasificación de agentes',
    modelRanking: 'Clasificación de modelos'
  },
  hint: {
    modelTrend: 'Ver las curvas de solicitudes/tokens/coste de este modelo para la misma ventana en Tendencias de uso'
  },

  top5: {
    title: "Clasificaciones Top 5 (modelos / proveedores / usuarios / tareas)",
    scopeNote: "Misma base que las estadísticas anteriores: modelos y proveedores son a nivel de solicitud (agregados por solicitud), usuarios y tareas a nivel de sesión (agregados por sesión); ambos grupos no deben sumarse.",
    models: "Top 5 modelos",
    providers: "Top 5 proveedores",
    users: "Top 5 usuarios",
    tasks: "Top 5 tareas"
  },

  range: {
    label: 'Periodo de informe',
    start: 'Fecha de inicio',
    end: 'Fecha de fin',
    preset7: 'Últimos 7 días',
    preset30: 'Últimos 30 días'
  },
  action: {
    refresh: 'Recargar los datos',
    retry: 'Reintentar',
    reset: 'Borrar los filtros',
    back: 'Volver a la clasificación de personas',
    viewDetail: 'Ver detalles',
    viewAllUsers: 'Ver todos los usuarios',
    viewAllModels: "Ver todos los modelos"
  },
  // Selector de ámbito del tablero multinivel (ronda 2026-12-02).
  // 统计面板口径披露（2026-12-03 审计收口轮）：org/user 两层 dashboard v2 暂不支持收窄。
  statsCaliber: {
    orgNotApplied: 'El panel de estadísticas aún no admite el filtrado por organización (muestra la vista de inquilino/todo el sitio); las tarjetas Top5 están filtradas por la organización seleccionada.',
    userNotApplied: 'El panel de estadísticas aún no admite el filtrado por usuario (muestra la vista de inquilino/todo el sitio); las tarjetas Top5 están filtradas por el usuario seleccionado.'
  },
  scope: {
    label: 'Ámbito del tablero',
    site: 'Todo el sitio',
    tenant: 'Inquilino',
    org: 'Organización',
    user: 'Usuario',
    allTenants: 'Todos los inquilinos',
    allOrgs: 'Todas las organizaciones',
    tenantLocked: 'Este inquilino',
    ownerPlaceholder: 'Introducir nombre de usuario (owner_user)…',
    summarySite: 'Todo el sitio (todos los inquilinos)',
    pickerTitle: 'Seleccionar ámbito del tablero',
    pickerHint: 'Elija organización y usuario paso a paso; tras confirmar, el tablero filtra según el ámbito elegido.',
    ownerSearchPlaceholder: 'Buscar nombre de usuario / nombre visible / correo…',
    allUsers: 'Todos los usuarios',
    noOrgs: 'Sin organizaciones en este inquilino',
    noUsers: 'No hay usuarios que coincidan',
    loadFailed: 'Error al cargar la lista, se puede reintentar',
    scopeOrgLabel: 'Organización',
    scopeUserLabel: 'Usuario',
    backfill: 'Confirmar'
  },
  // Barra de acciones de la vista de usuario: trío «información completa».
  ownerBar: {
    target: 'Usuario objetivo',
    profile: 'Perfil de uso',
    requests: 'Lista de solicitudes',
    config: 'Configuración'
  },
  metric: {    totalCost: 'Coste total',    sessionCount: 'Sesiones',
    taskCount: 'Tareas',
    rank: 'Posición actual',
    rankChange: 'Cambio de posición',
    internalCost: 'Coste interno (USD)',
    externalCost: 'Coste externo (créditos)'
  },

  trend: {
    sessions: 'Tendencia de sesiones',
    cost: 'Tendencia de coste',    tasks: 'Tendencia de tareas',
    rank: 'Evolución de la posición'
  },
  section: {    projects: 'Lista de proyectos',
    tasks: 'Lista de tareas',
    models: 'Uso del modelo',
    apiKeys: 'Uso de clave API'
  },
  col: {
    rank: 'Posición',
    owner: 'Persona',
    email: 'Correo electrónico',
    project: 'Proyecto',
    task: 'Tarea',
    agent: 'Agente',
    model: 'Modelo',
    provider: 'Proveedor',
    sessions: 'Sesiones',
    projects: 'Proyectos',
    tasks: 'Tareas',
    tokens: 'tokens',
    cost: 'Coste',
    requests: 'Solicitudes',
    modelsCount: "Modelos",
    users: 'Número de personas',
    cacheRate: 'Tasa de aciertos de caché',
    avgDuration: 'Duración promedio',
    successRate: 'Tasa de éxito',
    lastActive: 'Última actividad',
    latestTask: 'Última tarea',
    lastUsed: 'Último uso',
    keyAlias: 'Alias de clave',
    keyID: 'ID de clave',
    projectCount: 'Proyectos',
    topProject: 'Proyecto principal',
   avgResponseTime: 'Tiempo de respuesta promedio'
  },
  filter: {
    project: 'Filtrar por proyecto',
    sortBy: 'Ordenar por',
    order: 'Dirección de orden',
    apply: 'Aplicar filtros'
  },
  sort: {
    sessions: 'Sesiones',
    tokens: 'tokens',
    cost: 'Coste',
    cacheRate: 'Tasa de caché',
    successRate: 'Tasa de éxito',
    lastActive: 'Última actividad',
    users: 'Número de personas',
    requests: 'Solicitudes',
    lastUsed: 'Último uso'
  },
  order: {
    asc: 'Ascendente',
    desc: 'Descendente'
  },
  unit: {
    seconds: '{value} seg',
    milliseconds: '{value} milisegundos',
    percent: '{value} %',
    usd: '{value} USD',
    credits: '{value} créditos'
  },
  costNote: 'Los costes en USD y los créditos se muestran por separado. Un guion indica que faltan datos.',
  // ★ N9：外部コストが 0 のとき「—」を出す理由（0 と測定されたわけではない）。
  externalCostNotCarried:
    'Esta vista todavía no recopila los créditos externos por separado: el lado de escritura de créditos no está implementado, así que «—» significa «no recopilado», no «medido como cero».',
  state: {
    loading: 'Cargando el análisis de sesiones',
    loadingStats: 'Cargando estadísticas…',
    staleTitle: 'Los datos agregados se están actualizando',
    staleReason:
      'Las vistas agregadas han superado su margen de frescura, así que el servidor se niega a devolver cifras obsoletas. Vuelva a intentarlo en un momento.'
  },
  empty: {
    noResultOverview: 'No hay sesiones en este periodo. Pruebe con otro periodo de informe.',
    noResultUserRanking:
      'Nadie ha iniciado una sesión en este periodo. Pruebe con otro periodo o quite el filtro de proyecto.',
    filteredUserRanking:
      'Ningún registro de sesión coincide con los filtros actuales. Quite el filtro de proyecto para ver a todas las personas.',
    noResultUserDetail:
      'Esta persona no tiene registros de sesión en el periodo seleccionado. Pruebe con otro periodo.',
    noResultUserProjects:
      'Esta persona no tiene registros de proyecto en el periodo seleccionado. Pruebe con otro periodo.',
    noResultProjectTasks:
      'Este proyecto no tiene registros de tarea en el periodo seleccionado. Pruebe con otro periodo.',
    noResultAgentRanking:
      'No se ha usado ningún agente en este periodo. Pruebe con otro periodo de informe.',
    noResultModelRanking:
      'No se ha llamado a ningún modelo en este periodo. Pruebe con otro periodo de informe.',
  noResultUserModels: 'Esta persona no tiene registros de uso de modelos en el intervalo seleccionado; prueba con otro intervalo.',
  noResultUserAPIKeys: 'Esta persona no tiene registros de uso de claves API en el intervalo seleccionado; prueba con otro intervalo.'
  },
  error: {    userRankingFailed: 'No se ha podido cargar la clasificación de personas. Vuelva a intentarlo.',
    userDetailFailed: 'No se ha podido cargar el detalle de la persona. Vuelva a intentarlo.',
    userProjectsFailed: 'No se ha podido cargar la lista de proyectos. Vuelva a intentarlo.',
    projectTasksFailed: 'No se ha podido cargar la lista de tareas. Vuelva a intentarlo.',
    agentRankingFailed: 'No se ha podido cargar la clasificación de agentes. Vuelva a intentarlo.',
    modelRankingFailed: 'No se ha podido cargar la clasificación de modelos. Vuelva a intentarlo.',
  userModelsFailed: 'No se pudo cargar el uso de modelos. Inténtalo de nuevo.',
  userAPIKeysFailed: 'No se pudo cargar el uso de claves API. Inténtalo de nuevo.'
  }
  }

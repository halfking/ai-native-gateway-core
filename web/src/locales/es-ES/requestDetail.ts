// requestDetail.ts — Textos del panel de detalle de solicitud/sesión T9 (components/detail/*.vue)
// Cubre 8 paneles: RequestOverviewPanel / UnifiedRequestSessionDrawer /
// SessionTurnsSyncPane / CompressionRedactionPanel /
// ConversationMessagesPanel / RequestWaterfallPanel /
// MultimodalAttachmentsPanel / FlowTimingPanel
export default {
  // — RequestOverviewPanel —
  overview: {
    inFlight: 'En curso',
    persisted: 'Persistida',
    chips: {
      piiScrubbed: 'PII eliminada',
      thisTurnPii: 'PII eliminada en este turno',
      sensitivity: 'Comprobación de sensibilidad',
      auditScore: 'Auditoría {score}',
    },
    thisTurn: 'Q&A de este turno',
    viewFullConversation: 'Ver conversación completa',
    userLabel: 'Usuario',
    assistantLabel: 'Asistente',
    expand: 'Expandir todo',
    source: {
      memory: 'En memoria',
      file: 'Archivo local',
      requestLogs: 'Libro de solicitudes',
      sessionTurns: 'Turnos de sesión',
      liveStream: 'Transmisión en vivo',
    },
    labels: {
      requestId: 'ID de solicitud',
      requestTime: 'Hora de la solicitud',
      status: 'Estado',
      latency: 'Latencia',
      tenant: 'Tenant',
      success: 'Success',
      clientModel: 'Modelo del cliente',
      canonicalModel: 'Modelo saliente/canónico',
      provider: 'Proveedor',
      credential: 'Credencial',
      session: 'Session',
      sessionTitle: 'Título de sesión',
      taskId: 'ID de tarea',
      endUser: 'End User',
      token: 'Token',
      total: 'total',
      cache: 'Cache',
      costCredits: 'Cost / Credits',
      security: 'Seguridad / redacción',
      finishReason: 'finish_reason',
    },
  },
  // — UnifiedRequestSessionDrawer —
  drawer: {
    notFound: 'No se encontraron detalles de la solicitud',
    openInNewTab: 'Abrir solicitud {id} en una nueva pestaña',
    title: 'Detalle de solicitud / sesión',
    single: 'Solicitud única',
    turns: 'Turnos de la sesión',
    openFullPage: 'Abrir página completa',
    close: 'Cerrar',
    loading: 'Cargando…',
    tabs: {
      overview: 'Resumen',
      chat: 'Conversación',
      flow: 'Flujo',
      compress: 'Compresión y redacción',
      routing: 'Enrutamiento',
      raw: 'JSON sin procesar',
    },
    filterSessions: 'Filtrar sesiones',
  },
  // — SessionTurnsSyncPane —
  turns: {
    viewLabel: 'Vista por turnos',
    rawTree: 'Árbol sin procesar',
    truncatedHint: 'Mostrando solo un subconjunto de turnos (gran volumen de datos, lista truncada)',
    empty: 'Sin datos de conversación',
    badgeReply: 'Respuestas {count}',
    collapse: 'Contraer',
    expand: 'Expandir',
    allTurns: 'Todos los turnos',
    onlyThisTurn: 'Solo este turno #{number}',
    emptyHint: '(sin mensajes)',
    loading: 'Cargando turnos…',
    facet: {
      integrated: 'Integrado',
      system: 'Sistema',
      user: 'Usuario',
      tool: 'Herramienta',
      assistant: 'Modelo',
      children: 'Sub-solicitudes',
      compress: 'Compresión',
      security: 'Redacción de seguridad',
    },
    mappedToLogs: 'Corresponde a registros de solicitudes:',
    openSingle: 'Abrir en modo solicitud única',
    noChildren: 'Sin sub-solicitudes',
    switchHint: 'Cambie al modo «Solicitud única» y a la pestaña «Compresión y redacción» para ver la comparación en tres etapas.',
    noFacetMessages: '(sin mensajes {facet})',
  },
  // — CompressionRedactionPanel —
  compress: {
    title: 'Coincidencias de sensibilidad / marcadores',
    source: 'Origen: {src}',
    loading: 'Cargando coincidencias…',
    empty: 'Sin coincidencias de marcadores en esta sesión (puede haber expirado o no se activó la redacción).',
    headers: {
      placeholder: 'Marcador',
      kind: 'Tipo',
      index: 'Índice',
      maskedValue: 'Valor enmascarado',
      inRequest: 'En la solicitud',
    },
    yes: 'Sí',
    dash: '—',
    diffLoading: 'Cargando comparación compresión / redacción…',
    stageOriginal: 'Original',
    stageCompressed: 'Comprimido',
    stageRedacted: 'Seguridad / redacción',
    originalOnlyAdmin: 'El cuerpo original solo es visible para los superadministradores. La vista actual muestra el contenido comprimido y redactado.',
    coversRange: 'Cubre los turnos {start}–{end}',
    noSessionId: 'Sin ID de sesión; se muestra solo el contenido de respaldo request / outbound / response de esta solicitud.',
    sendLabel: 'Enviar',
    receiveLabel: 'Recibir',
  },
  // — ConversationMessagesPanel —
  conversation: {
    noReply: '(sin respuesta)',
    allFilter: 'Todo',
    mediaHint: 'Multimedia {count}',
    toolCall: 'Llamadas a herramientas:',
    noMessages: '(sin mensajes)',
    // ★ 2026-11-02：正文没落库时的中性空态（不是「无消息」）。
    bodyUnavailable: 'No se capturó ningún cuerpo para esta solicitud (cuerpo no persistido; no significa que la solicitud no tuviera conversación)',
    assistantReply: '[respuesta del asistente]',
    collapse: 'Contraer',
    expand: 'Expandir',
  },
  // — MultimodalAttachmentsPanel —
  attachments: {
    loading: 'Cargando metadatos de adjuntos…',
    total: '{count} elementos',
    byType: {
      image: '· Imagen {n}',
      audio: '· Audio {n}',
      video: '· Vídeo {n}',
      file: '· Archivo {n}',
    },
    allFilter: 'Todo',
    empty: 'No se encontraron imágenes / audio / vídeo en el cuerpo de la solicitud ni en los adjuntos persistidos.',
    openOrDownload: 'Abrir / Descargar',
    noPreviewUrl: 'Sin URL de previsualización',
    kindLabel: {
      image: 'Imagen',
      audio: 'Audio',
      video: 'Vídeo',
      file: 'Archivo',
    },
  },
  // — RequestWaterfallPanel —
  waterfall: {
    loading: 'Cargando cascada de despacho…',
    stageHeader: 'Etapas T0–T9',
    cols: {
      stage: 'Etapa',
      duration: 'Duración',
      source: 'Origen',
    },
    syntheticTag: 'Sintético',
    measuredTag: 'Medido',
    empty: 'Aún no hay línea de tiempo en cascada (la solicitud puede no haber entrado en el anillo de despacho o la BD no tiene T0).',
    noAttempts: 'No hay intentos registrados.',
  },
  // — FlowTimingPanel —
  flow: {
    loading: 'Cargando flujo…',
    total: 'Total',
    status: 'Estado {value}',
    failedAt: 'Falló en {stage}',
    source: 'Origen {src}',
    inProgress: 'in_progress',
    viewWaterfall: 'Ver cascada de despacho',
    viewRoutingRetry: 'Ver reintento de enrutamiento',
    empty: 'Sin eventos de enlace',
    noData: 'Sin datos de flujo',
    observationDegraded: 'Algunas observaciones del flujo están degradadas',
    diagram: {
      ariaLabel: 'Flujo de procesamiento de solicitudes', trackLabel: 'Secuencia de eventos del flujo',
      event: 'Evento de flujo', noData: 'Sin flujo observable', noEvents: 'Sin eventos de flujo',
      flags: { compression: 'Compresión', retry: 'Reintento', nodeSwitch: 'Cambio de nodo', degraded: 'Observación degradada' },
      evidenceLabel: 'Evidencia de enrutamiento y cascada', evidenceTitle: 'Intentos observados', waterfallAttempt: 'Intento de cascada #{number}', noDetails: 'Sin detalles adicionales', degraded: 'Observación degradada',
      lanesLabel: 'Carriles de intentos', lanesTitle: 'Intentos de journey observados', attemptLane: 'Intento #{number}', sourceJourney: 'Fuente journey', waterfallLabel: 'Barras de etapas waterfall', waterfallTitle: 'Barras de etapas waterfall', lastAttemptSemantics: 'Tiempo de la solicitud; T5–T9 puede reflejar el último intento', synthesizedBars: 'Las etapas sintetizadas indican marcas de tiempo ausentes (observación degradada).', requestTimeline: 'Línea temporal de la solicitud',
      legend: { success: 'Éxito', failed: 'Fallido/tiempo agotado', special: 'Compresión, reintento, cambio de nodo' }
    },
  },
  // — marcadores comunes —
 // — Subtask 3 (handoff §5): body_status two-state banners —
  // Fuente: turns[].body_status de /api/admin/sessions/detail; no de
  // /snapshot (allí no hay turns) ni de la lista /turns (solo metadatos).
  bodyStatus: {
    // Fuente: turns[].body_status de /api/admin/sessions/detail; no de
    // /snapshot (allí no hay turns). El backend solo emite
    // available | unavailable, nunca dropped: no existe ajuste de retención
    // para session_bodies ni tarea que borre sus filas. Ver CONTRACT en
    // admin/body_status.go.
    unavailableTitle: 'Algunos turnos no tienen cuerpo de solicitud/respuesta',
    unavailableBody: 'No se capturó cuerpo para estos turnos (la función está desactivada para ellos o el turno no tenía contenido). Los resúmenes, las métricas y el consumo de tokens no se ven afectados.',
    affectedTurns: 'Turnos afectados: {list}',
    dismiss: 'Entendido',
    consentOffTitle: 'La grabación del cuerpo de sesiones está desactivada',
    consentOffBody: 'La grabación de cuerpos está desactivada para este inquilino: los cuerpos de los turnos, los resúmenes y el contenido forense no están disponibles; el uso de tokens y la facturación no se ven afectados. Si necesita los cuerpos, pida a un administrador que la active para este inquilino.',
    consentOffInline: 'La grabación está desactivada; cuerpos y resúmenes no disponibles',

  },
}

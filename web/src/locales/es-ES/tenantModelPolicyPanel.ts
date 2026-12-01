// Spanish locale for TenantModelPolicyPanel
export default {
  title: 'Control de acceso a modelos',
  hint: 'Los modelos configurados aquí serán denegados para todas las claves API bajo este inquilino (403 model_forbidden). Tabla vacía = sin restricciones para este inquilino (predeterminado). La ruta model="auto" no está sujeta al control de acceso.',
  showDeleted: 'Mostrar eliminados',
  addButton: '+ Agregar modelo denegado',
  loading: 'Cargando…',

  table: {
    canonicalName: 'canonical_name',
    reason: 'reason',
    createdBy: 'created_by',
    createdAt: 'created_at',
    deletedAt: 'deleted_at',
    actions: 'Acciones',
  },

  actions: {
    softDelete: 'Eliminación lógica',
    restore: 'Restaurar',
  },

  empty: 'Sin políticas (todos los modelos permitidos por defecto)',

  audit: {
    title: 'Registro de auditoría',
    recent: '{count} entradas recientes',
    headers: {
      ts: 'ts',
      action: 'action',
      canonicalName: 'canonical_name',
      actor: 'actor',
      reason: 'reason',
    },
    actionLabels: {
      insert: 'Crear',
      update: 'Actualizar',
      delete: 'Eliminación lógica',
      undelete: 'Restaurar',
    },
  },

  dialog: {
    title: 'Agregar modelo denegado',
    hint: 'Seleccione varios modelos del catálogo para agregarlos en lote; los modelos que no estén en el catálogo pueden ingresarse manualmente abajo (debe coincidir con la tabla models_canonical).',
    pickModels: 'Seleccionar modelos',
    pickPlaceholder: 'Haga clic para elegir del catálogo de modelos (selección múltiple)…',
    pickTitle: 'Elegir modelos a denegar',
    pickedCount: '{count} seleccionados para agregar',
    pickedAllCovered: 'Todos los modelos elegidos ya están cubiertos — no hay nada nuevo que agregar',
    canonicalName: 'Entrada manual',
    canonicalNamePlaceholder: 'ej. minimax-m3',
    checkButton: 'Validar',
    checkSuccess: '✓ Encontrado en models_canonical (family={family}, modality={modality})',
    checkWarning: '⚠ Este canonical_name no está en models_canonical (escritura aún permitida, control defensivo)',
    reason: 'reason',
    reasonPlaceholder: 'Opcional, ej. control de costos',
    cancel: 'Cancelar',
    submit: 'Enviar',
    submitting: 'Enviando…',
  },

  confirm: {
    softDelete: '¿Confirmar eliminación lógica de la política {name}? (Recuperable)',
    batchDeleteCount: '{count} modelos seleccionados',
  },

  batch: {
    selectedCount: '{count} políticas seleccionadas',
    deleteSelected: 'Eliminar selección',
    clearSelection: 'Limpiar selección',
    selectAll: 'Seleccionar todo (excluye eliminados)',
    deleting: 'Eliminando…',
  },

  error: {
    loadFailed: 'No se pudo cargar la política de modelos del inquilino. Vuelva a intentarlo.',
    checkFailed: 'No se pudo completar la validación. Vuelva a intentarlo.',
    canonicalNameRequired: 'Elija un modelo arriba o ingrese un canonical_name manualmente',
    createFailed: 'No se pudo crear la política de modelos del inquilino. Vuelva a intentarlo.',
    deleteFailed: 'No se pudo eliminar la política de modelos del inquilino. Vuelva a intentarlo.',
    restoreFailed: 'No se pudo restablecer la política de modelos del inquilino. Vuelva a intentarlo.',
    batchPartialFailed: 'Algunas operaciones fallaron: {detail}',
  },
}

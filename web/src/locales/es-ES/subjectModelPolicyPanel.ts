// Spanish locale for SubjectModelPolicyPanel (Control de acceso a modelos org/usuario)
export default {
  title: 'Control de acceso a modelos',
  scopeOrg: 'Organización',
  scopeUser: '[REDACTED:account]',
  hint: 'Las políticas a nivel de organización se aplican a todos sus miembros; las políticas a nivel de usuario solo se aplican a este usuario. mode=deny lista negra (denegar solo los modelos listados); mode=allow lista blanca (permitir solo los modelos listados, lista vacía = permitir todo).',
  showDeleted: 'Mostrar eliminados',
  addButton: '+ Agregar modelo controlado',
  loading: 'Cargando…',

  table: {
    canonicalName: 'canonical_name',
    mode: 'mode',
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

  batch: {
    selectedCount: '{count} políticas seleccionadas',
    deleteSelected: 'Eliminar selección',
    clearSelection: 'Limpiar selección',
    selectAll: 'Seleccionar todo (excluye eliminados)',
    deleting: 'Eliminando…',
  },

  dialog: {
    title: 'Agregar modelo controlado',
    hint: 'Seleccione varios modelos del catálogo para agregarlos en lote; los modelos que no estén en el catálogo pueden ingresarse manualmente abajo.',
    pickModels: 'Seleccionar modelos',
    pickPlaceholder: 'Haga clic para elegir del catálogo de modelos (selección múltiple)…',
    pickTitle: 'Elegir modelos a controlar',
    pickedCount: '{count} seleccionados para agregar',
    pickedAllCovered: 'Todos los modelos elegidos ya están cubiertos — no hay nada nuevo que agregar',
    mode: 'Modo de política',
    modeDenyHint: 'deny=lista negra: solo se deniegan los modelos listados',
    modeAllowHint: 'allow=lista blanca: solo se permiten los modelos listados (lista vacía = permitir todo)',
    canonicalName: 'Entrada manual',
    canonicalNamePlaceholder: 'ej. minimax-m3',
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

  error: {
    loadFailed: 'No se pudieron cargar las políticas de modelos. Vuelva a intentarlo.',
    canonicalNameRequired: 'Elija un modelo arriba o ingrese un canonical_name manualmente',
    createFailed: 'No se pudo crear la política de modelos. Vuelva a intentarlo.',
    deleteFailed: 'No se pudo eliminar la política de modelos. Vuelva a intentarlo.',
    restoreFailed: 'No se pudo restablecer la política de modelos. Vuelva a intentarlo.',
    batchPartialFailed: 'Algunas operaciones fallaron: {detail}',
  },
}

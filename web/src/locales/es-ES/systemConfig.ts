// systemConfig.ts — Copy for the unified system configuration page (/admin/system-config).
// Namespace: title / desc / tabs / loadFailed / env.
// ★ Four tabs: timezone / environment variables / authentication (native to this page)
//   + runtime settings (embeds the legacy SettingsView: 11 config categories,
//   basic-settings panel, search, detail editor, rollback).
// ★ env namespace (2026-12-05 sensitive-value round): the env tab now shows which
//   environment file each value comes from (real path + line), whether it can be
//   edited in place, and lets a super administrator reveal a masked value.
export default {
  title: 'Configuración del sistema',
  desc: 'Gestiona en un solo lugar la zona horaria, las variables de entorno, la autenticación y la configuración en tiempo de ejecución',
  tabs: {
    timezone: 'Zona horaria',
    env: 'Variables de entorno',
    auth: 'Autenticación',
    runtime: 'Configuración en tiempo de ejecución',
  },
  loadFailed: 'No se pudieron cargar los datos de configuración del sistema. Solo se muestra la configuración en tiempo de ejecución.',
  env: {
    title: 'Variables de entorno',
    total: '{count} elementos en total',
    desc: 'La configuración del despliegue se muestra en modo solo lectura. Los valores sensibles están enmascarados; los superadministradores pueden mostrarlos y ver en qué archivo de entorno se define cada valor.',
    sensitiveGroup: 'Configuración sensible',
    sensitiveBadge: 'Sensible',
    unset: 'Sin definir',
    reveal: 'Mostrar',
    hide: 'Ocultar',
    revealing: 'Mostrando…',
    source: 'Ubicación',
    sourceUnknown: 'No localizado en esta instalación',
    ssot: 'Fuente de verdad',
    managedBy: 'Gestionado por',
    directWriteOk: 'Edición directa permitida',
    directWriteBlocked: 'Edición directa no permitida',
    reason: 'Motivo de la restricción',
    remediation: 'Vía de corrección correcta',
    effectiveAfter: 'Surte efecto',
    effectiveRestart: 'tras reiniciar el servicio',
    effectiveDeploy: 'tras el próximo despliegue',
    newValue: 'Valor nuevo',
    newValuePlaceholder: 'Introduce el valor nuevo de esta variable de entorno',
    writeTargets: 'Archivos que se van a escribir',
    writeNotice: 'El archivo de entorno se modifica en su sitio, guardando antes una copia de seguridad. El proceso en ejecución conserva el valor antiguo, así que hay que reiniciar el servicio.',
    actionUpdated: 'se reemplaza la línea existente',
    actionAppended: 'se añade una línea nueva',
    preview: 'Vista previa',
    previewing: 'Calculando la vista previa…',
    applying: 'Escribiendo…',
    applied: 'Escrito en {where}. Surte efecto {effective}.',
    valueRequired: 'Escribe primero un valor nuevo',
    footer: 'Las variables de entorno las aporta el proceso de despliegue. Los cambios solo surten efecto tras reiniciar el servicio y el siguiente despliegue puede sobrescribirlas.',
    categories: {
      database: 'Base de datos',
      redis: 'Caché de Redis',
      storage: 'Almacenamiento',
      server: 'Servidor',
      auth: 'Autenticación',
    },
  },
  billingWindowQuota: {
  },
}

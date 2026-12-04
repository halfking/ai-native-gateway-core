// systemConfig.ts — Copy for the unified system configuration page (/admin/system-config).
// Namespace: title / desc / tabs / loadFailed.
// ★ Four tabs: timezone / environment variables / authentication (native to this page)
//   + runtime settings (embeds the legacy SettingsView: 11 config categories,
//   basic-settings panel, search, detail editor, rollback).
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
}

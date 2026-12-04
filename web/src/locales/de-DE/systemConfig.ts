// systemConfig.ts — Copy for the unified system configuration page (/admin/system-config).
// Namespace: title / desc / tabs / loadFailed.
// ★ Four tabs: timezone / environment variables / authentication (native to this page)
//   + runtime settings (embeds the legacy SettingsView: 11 config categories,
//   basic-settings panel, search, detail editor, rollback).
export default {
  title: 'Systemkonfiguration',
  desc: 'Zeitzone, Umgebungsvariablen, Authentifizierung und Laufzeit-Einstellungen an einem Ort verwalten',
  tabs: {
    timezone: 'Zeitzone',
    env: 'Umgebungsvariablen',
    auth: 'Authentifizierung',
    runtime: 'Laufzeit-Einstellungen',
  },
  loadFailed: 'Systemkonfiguration konnte nicht geladen werden. Es werden nur Laufzeit-Einstellungen angezeigt.',
}

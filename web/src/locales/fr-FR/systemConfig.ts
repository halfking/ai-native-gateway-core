// systemConfig.ts — Copy for the unified system configuration page (/admin/system-config).
// Namespace: title / desc / tabs / loadFailed.
// ★ Four tabs: timezone / environment variables / authentication (native to this page)
//   + runtime settings (embeds the legacy SettingsView: 11 config categories,
//   basic-settings panel, search, detail editor, rollback).
export default {
  title: 'Configuration du système',
  desc: 'Gérer au même endroit le fuseau horaire, les variables d’environnement, l’authentification et les paramètres d’exécution',
  tabs: {
    timezone: 'Fuseau horaire',
    env: 'Variables d’environnement',
    auth: 'Authentification',
    runtime: 'Paramètres d’exécution',
  },
  loadFailed: 'Le chargement des données de configuration du système a échoué. Seuls les paramètres d’exécution sont affichés.',
}

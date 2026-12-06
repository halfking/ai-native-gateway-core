// systemConfig.ts — Copy for the unified system configuration page (/admin/system-config).
// Namespace: title / desc / tabs / loadFailed / env.
// ★ Four tabs: timezone / environment variables / authentication (native to this page)
//   + runtime settings (embeds the legacy SettingsView: 11 config categories,
//   basic-settings panel, search, detail editor, rollback).
// ★ env namespace (2026-12-05 sensitive-value round): the env tab now shows which
//   environment file each value comes from (real path + line), whether it can be
//   edited in place, and lets a super administrator reveal a masked value.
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
  env: {
    title: 'Variables d’environnement',
    total: '{count} éléments au total',
    desc: 'La configuration du déploiement est affichée en lecture seule. Les valeurs sensibles sont masquées ; les superadministrateurs peuvent les afficher et voir dans quel fichier d’environnement chaque valeur est définie.',
    sensitiveGroup: 'Configuration sensible',
    sensitiveBadge: 'Sensible',
    unset: 'Non défini',
    reveal: 'Afficher',
    hide: 'Masquer',
    revealing: 'Affichage…',
    source: 'Emplacement',
    sourceUnknown: 'Non localisé dans ce déploiement',
    ssot: 'Source de vérité',
    managedBy: 'Géré par',
    directWriteOk: 'Modification directe autorisée',
    directWriteBlocked: 'Modification directe non autorisée',
    reason: 'Motif de cette limite',
    remediation: 'Voie de correction adaptée',
    effectiveAfter: 'Prend effet',
    effectiveRestart: 'après le redémarrage du service',
    effectiveDeploy: 'après le prochain déploiement',
    newValue: 'Nouvelle valeur',
    newValuePlaceholder: 'Saisissez la nouvelle valeur de cette variable d’environnement',
    writeTargets: 'Fichiers qui vont être écrits',
    writeNotice: 'Le fichier d’environnement est modifié sur place, une sauvegarde étant faite au préalable. Le processus en cours conserve l’ancienne valeur ; il faut redémarrer le service.',
    actionUpdated: 'la ligne existante sera remplacée',
    actionAppended: 'une nouvelle ligne sera ajoutée',
    preview: 'Aperçu',
    previewing: 'Aperçu en cours…',
    applying: 'Écriture…',
    applied: 'Écrit dans {where}. Prend effet {effective}.',
    valueRequired: 'Saisissez d’abord une nouvelle valeur',
    footer: 'Les variables d’environnement sont fournies par le processus de déploiement. Une modification ne prend effet qu’après le redémarrage du service et le déploiement suivant peut l’écraser.',
    categories: {
      database: 'Base de données',
      redis: 'Cache Redis',
      storage: 'Stockage',
      server: 'Serveur',
      auth: 'Authentification',
    },
  },
  billingWindowQuota: {
  },
}

// sessionAnalytics.ts — Textes de l’analyse des sessions (fr-FR).
export default {
  title: 'Analyse des sessions',
  topUsersTitle: 'Top 10 Utilisateurs Actifs',
  nav: {    userRanking: 'Classement des personnes',
    userDetail: 'Détail de la personne',
    agentRanking: 'Classement des agents',
    modelRanking: 'Classement des modèles'
  },
  hint: {
    modelTrend: 'Voir les courbes requêtes/jetons/coût de ce modèle pour la même fenêtre dans Tendances d\'utilisation'
  },

  top5: {
    title: "Classements Top 5 (modèles / fournisseurs / utilisateurs / tâches)",
    scopeNote: "Même base que les statistiques ci-dessus : les modèles et les fournisseurs sont au niveau requête (agrégés par requête), les utilisateurs et les tâches au niveau session (agrégés par session) ; les deux groupes ne doivent pas être additionnés.",
    models: "Top 5 modèles",
    providers: "Top 5 fournisseurs",
    users: "Top 5 utilisateurs",
    tasks: "Top 5 tâches"
  },

  range: {
    label: 'Période de rapport',
    start: 'Date de début',
    end: 'Date de fin',
    preset7: '7 derniers jours',
    preset30: '30 derniers jours'
  },
  action: {
    refresh: 'Recharger les données',
    retry: 'Réessayer',
    reset: 'Effacer les filtres',
    back: 'Retour au classement des personnes',
    viewDetail: 'Voir les détails',
    viewAllUsers: 'Voir tous les utilisateurs',
    viewAllModels: "Voir tous les modèles"
  },
  // Sélecteur de portée du tableau multi-niveaux (cycle 2026-12-02).
  // 统计面板口径披露（2026-12-03 审计收口轮）：org/user 两层 dashboard v2 暂不支持收窄。
  statsCaliber: {
    orgNotApplied: "Le panneau de statistiques ne prend pas encore en charge le filtrage par organisation (il affiche la vue tenant/site) ; les cartes Top5 sont filtrées selon l'organisation choisie.",
    userNotApplied: "Le panneau de statistiques ne prend pas encore en charge le filtrage par utilisateur (il affiche la vue tenant/site) ; les cartes Top5 sont filtrées selon l'utilisateur choisi."
  },
  scope: {
    label: 'Portée du tableau',
    site: 'Tout le site',
    tenant: 'Client',
    org: 'Organisation',
    user: 'Utilisateur',
    allTenants: 'Tous les clients',
    allOrgs: 'Toutes les organisations',
    tenantLocked: 'Ce client',
    ownerPlaceholder: "Saisir le nom d'utilisateur (owner_user)…",
    summarySite: 'Tout le site (tous les clients)',
    pickerTitle: 'Choisir la portée du tableau',
    pickerHint: "Choisissez l'organisation et l'utilisateur étape par étape ; après confirmation, le tableau filtre selon la portée choisie.",
    ownerSearchPlaceholder: "Rechercher nom d'utilisateur / nom affiché / e-mail…",
    allUsers: 'Tous les utilisateurs',
    noOrgs: 'Aucune organisation dans ce client',
    noUsers: 'Aucun utilisateur correspondant',
    loadFailed: 'Échec du chargement de la liste, réessai possible',
    scopeOrgLabel: 'Organisation',
    scopeUserLabel: 'Utilisateur',
    backfill: 'Confirmer'
  },
  // Barre d'actions de la vue utilisateur : trio « profil complet ».
  ownerBar: {
    target: 'Utilisateur cible',
    profile: "Profil d'utilisation",
    requests: 'Liste des requêtes',
    config: 'Paramétrage'
  },
  metric: {    totalCost: 'Dépense totale',    sessionCount: 'Sessions au total',
    taskCount: 'Tâches',
    rank: 'Rang actuel',
    rankChange: 'Évolution du rang',
    internalCost: 'Coût interne (USD)',
    externalCost: 'Coût externe (crédits)'
  },

  trend: {
    sessions: 'Évolution des sessions',
    cost: 'Évolution des dépenses',    tasks: 'Évolution des tâches',
    rank: 'Mouvement du rang'
  },
  section: {    projects: 'Liste des projets',
    tasks: 'Liste des tâches',
    models: 'Utilisation du modèle',
    apiKeys: 'Utilisation de la clé API'
  },
  col: {
    rank: 'Rang',
    owner: 'Personne',
    email: 'E-mail',
    project: 'Projet',
    task: 'Tâche',
    agent: 'Agent IA',
    model: 'Modèle',
    provider: 'Fournisseur',
    sessions: 'Total de sessions',
    projects: 'Projets',
    tasks: 'Tâches',
    tokens: 'tokens',
    cost: 'Dépense',
    requests: 'Requêtes',
    modelsCount: "Modèles",
    users: 'Nombre de personnes',
    cacheRate: 'Taux de succès du cache',
    avgDuration: 'Durée moyenne',
    successRate: 'Taux de réussite',
    lastActive: 'Dernière activité',
    latestTask: 'Dernière tâche',
    lastUsed: 'Dernière utilisation',
    keyAlias: 'Alias de clé',
    keyID: 'ID de clé',
    projectCount: 'Projets',
    topProject: 'Projet principal',
    avgResponseTime: 'Temps de réponse moyen'
  },
  filter: {
    project: 'Filtrer par projet',
    sortBy: 'Trier par',
    order: 'Ordre de tri',
    apply: 'Appliquer les filtres'
  },
  sort: {
    sessions: 'Nombre de sessions',
    tokens: 'tokens',
    cost: 'Dépense',
    cacheRate: 'Taux de cache',
    successRate: 'Taux de réussite',
    lastActive: 'Dernière activité',
    users: 'Nombre de personnes',
    requests: 'Requêtes',
    lastUsed: 'Dernière utilisation'
  },
  order: {
    asc: 'Croissant',
    desc: 'Décroissant'
  },
  unit: {
    seconds: '{value} sec',
    milliseconds: '{value} millisecondes',
    percent: '{value} %',
    usd: '{value} USD',
    credits: '{value} crédits'
  },
  costNote: 'Les coûts en USD et les crédits sont affichés séparément. Un tiret indique que les données manquent.',
  // ★ N9：外部コストが 0 のとき「—」を出す理由（0 と測定されたわけではない）。
  externalCostNotCarried:
    'Cette vue ne porte pas encore les crédits externes séparément : l’écriture des crédits n’est pas en place, donc « — » signifie « non collecté », et non « mesuré à zéro ».',
  state: {
    loading: 'Chargement de l’analyse des sessions',
    loadingStats: 'Chargement des statistiques…',
    staleTitle: 'Les agrégats sont en cours de rafraîchissement',
    staleReason:
      'Les vues agrégées ont dépassé leur délai de fraîcheur, le serveur refuse donc de renvoyer des chiffres périmés. Réessayez dans un instant.'
  },
  empty: {
    noResultOverview: 'Aucune session sur cette période. Essayez une autre période de rapport.',
    noResultUserRanking:
      'Personne n’a lancé de session sur cette période. Essayez une autre période ou retirez le filtre de projet.',
    filteredUserRanking:
      'Aucun enregistrement de session ne correspond aux filtres actuels. Retirez le filtre de projet pour voir tout le monde.',
    noResultUserDetail:
      'Cette personne n’a aucun enregistrement de session sur la période sélectionnée. Essayez une autre période.',
    noResultUserProjects:
      'Cette personne n’a aucun enregistrement de projet sur la période sélectionnée. Essayez une autre période.',
    noResultProjectTasks:
      'Ce projet n’a aucun enregistrement de tâche sur la période sélectionnée. Essayez une autre période.',
    noResultAgentRanking:
      'Aucun agent n’a été utilisé sur cette période. Essayez une autre période de rapport.',
    noResultModelRanking:
      'Aucun modèle n’a été appelé sur cette période. Essayez une autre période de rapport.',
  noResultUserModels: 'Cette personne n\'a aucun enregistrement d\'utilisation des modèles sur la période sélectionnée ; essayez une autre période.',
  noResultUserAPIKeys: 'Cette personne n\'a aucun enregistrement d\'utilisation de clés API sur la période sélectionnée ; essayez une autre période.'
  },
  error: {    userRankingFailed: 'Le classement des personnes n’a pas pu être chargé. Veuillez réessayer.',
    userDetailFailed: 'Le détail de la personne n’a pas pu être chargé. Veuillez réessayer.',
    userProjectsFailed: 'La liste des projets n’a pas pu être chargée. Veuillez réessayer.',
    projectTasksFailed: 'La liste des tâches n’a pas pu être chargée. Veuillez réessayer.',
    agentRankingFailed: 'Le classement des agents n’a pas pu être chargé. Veuillez réessayer.',
    modelRankingFailed: 'Le classement des modèles n’a pas pu être chargé. Veuillez réessayer.',
  userModelsFailed: 'Impossible de charger l\'utilisation des modèles. Veuillez réessayer.',
  userAPIKeysFailed: 'Impossible de charger l\'utilisation des clés API. Veuillez réessayer.'
  }
  }

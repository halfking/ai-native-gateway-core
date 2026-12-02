// French locale for SubjectModelPolicyPanel (Contrôle d'accès aux modèles org/utilisateur)
export default {
  title: 'Contrôle d\'accès aux modèles',
  scopeOrg: 'Organisation',
  scopeUser: 'Utilisateur',
  hint: 'Les stratégies au niveau de l\'organisation s\'appliquent à tous ses membres ; les stratégies au niveau utilisateur s\'appliquent uniquement à cet utilisateur. mode=deny liste noire (refuser uniquement les modèles listés) ; mode=allow liste blanche (autoriser uniquement les modèles listés, liste vide = tout autoriser).',
  showDeleted: 'Afficher les supprimés',
  addButton: '+ Ajouter un modèle contrôlé',
  loading: 'Chargement…',

  table: {
    canonicalName: 'canonical_name',
    mode: 'mode',
    reason: 'reason',
    createdBy: 'created_by',
    createdAt: 'created_at',
    deletedAt: 'deleted_at',
    actions: 'Actions',
  },

  actions: {
    softDelete: 'Supprimer logiquement',
    restore: 'Restaurer',
  },

  empty: 'Aucune stratégie (tous les modèles autorisés par défaut)',

  batch: {
    selectedCount: '{count} stratégies sélectionnées',
    deleteSelected: 'Supprimer la sélection',
    clearSelection: 'Effacer la sélection',
    selectAll: 'Tout sélectionner (hors supprimés)',
    deleting: 'Suppression…',
  },

  dialog: {
    title: 'Ajouter un modèle contrôlé',
    hint: 'Sélectionnez plusieurs modèles du catalogue pour un ajout groupé ; les modèles absents du catalogue peuvent être saisis manuellement ci-dessous.',
    pickModels: 'Sélectionner des modèles',
    pickPlaceholder: 'Cliquez pour choisir dans le catalogue (multi-sélection)…',
    pickTitle: 'Choisir les modèles à contrôler',
    pickedCount: '{count} sélectionnés à ajouter',
    pickedAllCovered: 'Tous les modèles choisis sont déjà couverts — rien de nouveau à ajouter',
    mode: 'Mode de stratégie',
    modeDenyHint: 'deny=liste noire : seuls les modèles listés sont refusés',
    modeAllowHint: 'allow=liste blanche : seuls les modèles listés sont autorisés (liste vide = tout autoriser)',
    canonicalName: 'Saisie manuelle',
    canonicalNamePlaceholder: 'par ex. minimax-m3',
    reason: 'reason',
    reasonPlaceholder: 'Facultatif, par ex. contrôle des coûts',
    cancel: 'Annuler',
    submit: 'Soumettre',
    submitting: 'Soumission…',
  },

  confirm: {
    softDelete: 'Confirmer la suppression logique de la stratégie {name}? (Récupérable)',
    batchDeleteCount: '{count} modèles sélectionnés',
  },

  error: {
    loadFailed: 'Le chargement des stratégies de modèles a échoué. Veuillez réessayer.',
    canonicalNameRequired: 'Choisissez un modèle ci-dessus ou saisissez un canonical_name manuellement',
    createFailed: 'La création de la stratégie de modèles a échoué. Veuillez réessayer.',
    deleteFailed: 'La suppression de la stratégie de modèles a échoué. Veuillez réessayer.',
    restoreFailed: 'La restauration de la stratégie de modèles n\'a pas pu aboutir. Veuillez réessayer.',
    batchPartialFailed: 'Certaines opérations ont échoué : {detail}',
  },
}

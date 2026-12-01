// French locale for TenantModelPolicyPanel
export default {
  title: 'Contrôle d\'accès aux modèles',
  hint: 'Les modèles configurés ici seront refusés pour toutes les clés API sous ce locataire (403 model_forbidden). Table vide = aucune restriction pour ce locataire (par défaut). Le chemin model="auto" n\'est pas soumis au contrôle d\'accès.',
  showDeleted: 'Afficher les supprimés',
  addButton: '+ Ajouter un modèle refusé',
  loading: 'Chargement…',

  table: {
    canonicalName: 'canonical_name',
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

  audit: {
    title: 'Journal d\'audit',
    recent: '{count} entrées récentes',
    headers: {
      ts: 'ts',
      action: 'action',
      canonicalName: 'canonical_name',
      actor: 'actor',
      reason: 'reason',
    },
    actionLabels: {
      insert: 'Créer',
      update: 'Mettre à jour',
      delete: 'Supprimer logiquement',
      undelete: 'Restaurer',
    },
  },

  dialog: {
    title: 'Ajouter un modèle refusé',
    hint: 'Sélectionnez plusieurs modèles du catalogue pour un ajout groupé ; les modèles absents du catalogue peuvent être saisis manuellement ci-dessous (doit correspondre à la table models_canonical).',
    pickModels: 'Sélectionner des modèles',
    pickPlaceholder: 'Cliquez pour choisir dans le catalogue (multi-sélection)…',
    pickTitle: 'Choisir les modèles à refuser',
    pickedCount: '{count} sélectionnés à ajouter',
    pickedAllCovered: 'Tous les modèles choisis sont déjà couverts — rien de nouveau à ajouter',
    canonicalName: 'Saisie manuelle',
    canonicalNamePlaceholder: 'par ex. minimax-m3',
    checkButton: 'Valider',
    checkSuccess: '✓ Trouvé dans models_canonical (family={family}, modality={modality})',
    checkWarning: '⚠ Ce canonical_name n\'est pas dans models_canonical (écriture toujours autorisée, contrôle défensif)',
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

  batch: {
    selectedCount: '{count} stratégies sélectionnées',
    deleteSelected: 'Supprimer la sélection',
    clearSelection: 'Effacer la sélection',
    selectAll: 'Tout sélectionner (hors supprimés)',
    deleting: 'Suppression…',
  },

  error: {
    loadFailed: 'Le chargement de la stratégie de modèles du locataire a échoué. Veuillez réessayer.',
    checkFailed: 'Le contrôle d\'accès aux modèles n\'a pas pu aboutir. Veuillez réessayer.',
    canonicalNameRequired: 'Choisissez un modèle ci-dessus ou saisissez un canonical_name manuellement',
    createFailed: 'La création de la stratégie de modèles du locataire a échoué. Veuillez réessayer.',
    deleteFailed: 'La suppression de la stratégie de modèles du locataire a échoué. Veuillez réessayer.',
    restoreFailed: 'La restauration de la stratégie de modèles du locataire n\'a pas pu aboutir. Veuillez réessayer.',
    batchPartialFailed: 'Certaines opérations ont échoué : {detail}',
  },
}

export default {
  orgUsersSubtitle: 'Organization users window quota',
  balance: 'Balance',
  limit: 'Limit',
  utilization: 'Utilization',

  title: 'Gestion des quotas de fenêtre',
  
  button: {
    config: 'Configurer les quotas',
    reset: 'Réinitialiser',
  },
  
  chart: {
    dailyCredits: 'Utilisation quotidienne des 7 derniers jours',
    used: 'Utilisé',
    limit: 'Limite de quota',
    remaining: 'Restant',
    status: 'Statut',
    utilization: 'Taux d\'utilisation',
    period: 'Période de fenêtre',
    timeRemaining: 'Temps restant',
  },
  
  label: {
    tenant: 'Locataire',
    limitCredits: 'Limite de quota (crédits)',
    overagePolicy: 'Politique de dépassement',
    period: 'Période de fenêtre',
    used: 'Utilisé',
  },
  
  placeholder: {
    limitCredits: 'Entrez la limite de quota',
    overagePolicy: 'Sélectionnez une politique de dépassement',
  },
  
  policy: {
    bill: {
      label: 'Facturation (continuer et facturer)',
    },
    warn: {
      label: 'Avertissement (permettre mais enregistrer)',
    },
    block: {
      label: 'Bloquer (rejeter les demandes)',
    },
  },
  
  status: {
    unlimited: 'Illimité',
    normal: 'Normal',
    nearLimit: 'Proche de la limite',
    overlimit: 'Dépassé',
  },
  
  text: {
    unlimited: 'Illimité',
    expired: 'Expiré',
    modified: 'Modifié',
  },
  
  hint: {
    zeroUnlimited: 'Mettez à 0 pour illimité',
  },
  
  unit: {
    credits: 'crédits',
  },
  
  dialog: {
    confirmSave: 'Confirmer l\'enregistrement de la configuration des quotas de fenêtre?',
    confirmCancel: 'Vous avez des modifications non enregistrées. Confirmer l\'annulation?',
    confirmReset: 'Confirmer la réinitialisation à la configuration par défaut? Cette action ne peut pas être annulée.',
  },
  
  message: {
    saveSuccess: 'Enregistré avec succès',
    noChanges: 'Aucune modification',
  },
  
  error: {
    tenantRequired: 'Veuillez d\'abord sélectionner un locataire',
    notTokenPlanMode: 'Le locataire actuel n\'a pas activé le mode de facturation token_plan et ne peut pas utiliser les fonctionnalités de quota de fenêtre',
    saveFailed: 'Échec de l\'enregistrement',
    invalidLimit: 'La limite de quota de {window} doit être supérieure ou égale à 0',
    invalidPolicy: 'La politique de dépassement de {window} est invalide, veuillez sélectionner une politique valide',
    notTokenPlanModeWithMode: 'Le locataire actuel est en mode de facturation {mode} et ne peut pas utiliser les quotas par fenêtre',
    usageLoadFailed: 'L’utilisation du quota de fenêtre n’a pas pu être chargée. Veuillez réessayer.',
  },
  
  note: {
    configApplies: 'La configuration prend effet immédiatement, affectant toutes les demandes utilisant les clés API de ce locataire',
    overagePolicies: 'Description de la politique de dépassement: facturation=facturer et continuer, avertissement=permettre et enregistrer, blocage=rejeter les demandes',
  },
  window: {
    fiveHour: 'Fenêtre de 5 heures',
    weekly: 'Fenêtre hebdomadaire',
    monthly: 'Fenêtre mensuelle',
  },
};

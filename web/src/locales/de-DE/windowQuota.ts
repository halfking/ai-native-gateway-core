export default {
  orgUsersSubtitle: 'Organization users window quota',
  balance: 'Balance',
  limit: 'Limit',
  utilization: 'Utilization',

  title: 'Fensterkontingent-Verwaltung',
  
  button: {
    config: 'Kontingent konfigurieren',
    reset: 'Zurücksetzen',
  },
  
  chart: {
    dailyCredits: 'Tägliche Nutzung der letzten 7 Tage',
    used: 'Verwendet',
    limit: 'Kontingentlimit',
    remaining: 'Verbleibend',
    status: 'Status',
    utilization: 'Auslastung',
    period: 'Fensterzeitraum',
    timeRemaining: 'Verbleibende Zeit',
  },
  
  label: {
    tenant: 'Mandant',
    limitCredits: 'Kontingentlimit (Kredite)',
    overagePolicy: 'Überschreitungsrichtlinie',
    period: 'Fensterzeitraum',
    used: 'Verwendet',
  },
  
  placeholder: {
    limitCredits: 'Kontingentlimit eingeben',
    overagePolicy: 'Wählen Sie eine Überschreitungsrichtlinie',
  },
  
  policy: {
    bill: {
      label: 'Abrechnung (Dienst fortsetzen und berechnen)',
    },
    warn: {
      label: 'Warnung (Überschreitung erlauben, aber aufzeichnen)',
    },
    block: {
      label: 'Blockieren (Anfragen ablehnen)',
    },
  },
  
  status: {
    unlimited: 'Unbegrenzt',
    normal: 'Normal',
    nearLimit: 'Nahe am Limit',
    overlimit: 'Überschritten',
  },
  
  text: {
    unlimited: 'Unbegrenzt',
    expired: 'Abgelaufen',
    modified: 'Geändert',
  },
  
  hint: {
    zeroUnlimited: 'Auf 0 setzen für unbegrenzt',
  },
  
  unit: {
    credits: 'Kredite',
  },
  
  dialog: {
    confirmSave: 'Änderungen an der Fensterkontingent-Konfiguration speichern?',
    confirmCancel: 'Nicht gespeicherte Änderungen verwerfen?',
    confirmReset: 'Alle Fensterkontingent-Konfigurationen zurücksetzen? Diese Aktion kann nicht rückgängig gemacht werden.',
  },
  
  message: {
    saveSuccess: 'Erfolgreich gespeichert',
    noChanges: 'Keine Änderungen',
  },
  
  error: {
    tenantRequired: 'Bitte zuerst einen Mandanten auswählen',
    notTokenPlanMode: "Der aktuelle Mandant hat den token_plan Abrechnungsmodus nicht aktiviert und kann Fensterkontingent-Funktionen nicht verwenden",
    saveFailed: 'Speichern fehlgeschlagen',
    invalidLimit: 'Das Kontingentlimit für {window} muss größer oder gleich 0 sein',
    invalidPolicy: 'Die Überschreitungsrichtlinie für {window} ist ungültig, bitte wählen Sie eine gültige Richtlinie',
    notTokenPlanModeWithMode: 'Der aktuelle Mandant befindet sich im Abrechnungsmodus {mode} und kann Fensterkontingent-Funktionen nicht verwenden',
    usageLoadFailed: 'Die Nutzung des Fensterkontingents konnte nicht geladen werden. Bitte erneut versuchen.',
  },
  
  note: {
    configApplies: 'Die Konfiguration wird sofort wirksam und beeinflusst alle Anfragen mit API-Schlüsseln dieses Mandanten',
    overagePolicies: 'Überschreitungsrichtlinie: Abrechnung=Abrechnung und Dienst fortsetzen, Warnung=Überschreitung erlauben und aufzeichnen, Blockieren=Anfragen ablehnen',
  },
  window: {
    fiveHour: '5-Stunden-Fenster',
    weekly: 'Wochenfenster',
    monthly: 'Monatsfenster',
  },
};

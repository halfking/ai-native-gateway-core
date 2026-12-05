// sessionAnalytics.ts — Texte der Sitzungsanalyse (de-DE).
export default {
  title: 'Sitzungsanalyse',
  topUsersTitle: 'Top 10 Aktive Benutzer',
  nav: {    userRanking: 'Personenrangliste',
    userDetail: 'Personendetails',
    agentRanking: 'Agentenrangliste',
    modelRanking: 'Modellrangliste'
  },
  hint: {
    modelTrend: 'Verlauf dieses Modells (Anfragen/Token/Kosten) für denselben Zeitraum in den Nutzungstrends ansehen'
  },

  top5: {
    title: "Top-5-Ranglisten (Modelle / Anbieter / Benutzer / Aufgaben)",
    scopeNote: "Gleiche Basis wie die Statistik oben: Modelle und Anbieter sind auf Anfrage-Ebene (nach Anfragen aggregiert), Benutzer und Aufgaben auf Sitzungs-Ebene (nach Sitzungen aggregiert); die beiden Gruppen dürfen nicht addiert werden.",
    models: "Top 5 Modelle",
    providers: "Top 5 Anbieter",
    users: "Top 5 Benutzer",
    tasks: "Top 5 Aufgaben"
  },

  range: {
    label: 'Berichtszeitraum',
    start: 'Startdatum',
    end: 'Enddatum',
    preset7: 'Letzte 7 Tage',
    preset30: 'Letzte 30 Tage'
  },
  action: {
    refresh: 'Daten neu laden',
    retry: 'Erneut versuchen',
    reset: 'Filter zurücksetzen',
    back: 'Zurück zur Personenrangliste',
    viewDetail: 'Details anzeigen',
    viewAllUsers: 'Alle Benutzer anzeigen',
    viewAllModels: "Alle Modelle anzeigen"
  },
  // Mehrstufiger Board-Bereichswähler (Runde 2026-12-02, Nutzerprofil).
  // 统计面板口径披露（2026-12-03 审计收口轮）：org/user 两层 dashboard v2 暂不支持收窄。
  statsCaliber: {
    orgNotApplied: 'Das Statistik-Panel unterstützt die Einschränkung nach Organisation noch nicht (es zeigt die Mandanten-/systemweite Sicht); die Top5-Karten sind nach der gewählten Organisation gefiltert.',
    userNotApplied: 'Das Statistik-Panel unterstützt die Einschränkung nach Benutzer noch nicht (es zeigt die Mandanten-/systemweite Sicht); die Top5-Karten sind nach dem gewählten Benutzer gefiltert.'
  },
  scope: {
    label: 'Board-Bereich',
    site: 'Ganzes System',
    tenant: 'Mandant',
    org: 'Organisation',
    user: 'Benutzer',
    allTenants: 'Alle Mandanten',
    allOrgs: 'Alle Organisationen',
    tenantLocked: 'Dieser Mandant',
    ownerPlaceholder: 'Benutzernamen eingeben (owner_user)…',
    summarySite: 'Ganzes System (alle Mandanten)',
    pickerTitle: 'Board-Bereich wählen',
    pickerHint: 'Organisation und Benutzer schrittweise wählen; nach Bestätigung filtert das Board nach dem gewählten Bereich.',
    ownerSearchPlaceholder: 'Benutzername / Anzeigename / E-Mail suchen…',
    allUsers: 'Alle Benutzer',
    noOrgs: 'Keine Organisationen in diesem Mandanten',
    noUsers: 'Keine passenden Benutzer',
    loadFailed: 'Liste konnte nicht geladen werden, Wiederholung möglich',
    scopeOrgLabel: 'Organisation',
    scopeUserLabel: 'Benutzer',
    backfill: 'Bestätigen'
  },
  // Aktionsleiste der Benutzersicht: „Vollständige Info" (drei Einträge).
  ownerBar: {
    target: 'Zielbenutzer',
    profile: 'Nutzungsprofil',
    requests: 'Anfragenliste',
    config: 'Konfiguration'
  },
  metric: {    totalCost: 'Gesamtkosten',    sessionCount: 'Sitzungen',
    taskCount: 'Aufgaben',
    rank: 'Aktueller Rang',
    rankChange: 'Rangänderung',
    internalCost: 'Interne Kosten (USD)',
    externalCost: 'Externe Kosten (Credits)'
  },

  trend: {
    sessions: 'Sitzungsverlauf',
    cost: 'Kostenverlauf',    tasks: 'Aufgabenverlauf',
    rank: 'Rangverlauf'
  },
  section: {    projects: 'Projektliste',
    tasks: 'Aufgabenliste',
    models: 'Modellverwendung',
    apiKeys: 'API-Schlüsselverwendung'
  },
  col: {
    rank: 'Rang',
    owner: 'Personen',
    email: 'E-Mail',
    project: 'Projekt',
    task: 'Aufgabe',
    agent: 'KI-Agent',
    model: 'Modell',
    provider: 'Anbieter',
    sessions: 'Sitzungen',
    projects: 'Projekte',
    tasks: 'Aufgaben',
    tokens: 'tokens',
    cost: 'Kosten',
    requests: 'Anfragen',
    modelsCount: "Modelle",
    users: 'Personenzahl',
    cacheRate: 'Cache-Trefferquote',
    avgDuration: 'Durchschnittliche Dauer',
    successRate: 'Erfolgsquote',
    lastActive: 'Zuletzt aktiv',
    latestTask: 'Letzte Aufgabe',
    lastUsed: 'Zuletzt verwendet',
    keyAlias: 'Schlüsselalias',
    keyID: 'Schlüssel-ID',
projectCount: 'Projekte',
    topProject: 'Top-Projekt',
    avgResponseTime: 'Durchschn. Antwortzeit'
  },
  filter: {
    project: 'Nach Projekt filtern',
    sortBy: 'Sortierung nach',
    order: 'Reihenfolge',
    apply: 'Filter anwenden'
  },
  sort: {
    sessions: 'Sitzungen',
    tokens: 'tokens',
    cost: 'Kosten',
    cacheRate: 'Cache-Rate',
    successRate: 'Erfolgsrate',
    lastActive: 'Zuletzt aktiv',
    users: 'Personen',
    requests: 'Anfragen',
    lastUsed: 'Zuletzt verwendet'
  },
  order: {
    asc: 'Aufsteigend',
    desc: 'Absteigend'
  },
  unit: {
    seconds: '{value} Sekunden',
    milliseconds: '{value} Millisekunden',
    percent: '{value} %',
    usd: '{value} USD',
    credits: '{value} Credits'
  },
  costNote: 'USD-Kosten und Guthabenpunkte werden getrennt angezeigt. Ein Strich bedeutet, dass Nachweise fehlen.',
  // ★ N9：外部コストが 0 のとき「—」を出す理由（0 と測定されたわけではない）。
  externalCostNotCarried:
    'Diese Ansicht führt externe Credits noch nicht separat mit: Die Credit-Schreibseite ist nicht umgesetzt, „—“ bedeutet daher „nicht erfasst“ und nicht „als 0 gemessen“.',
  state: {
    loading: 'Sitzungsanalyse wird geladen',
    loadingStats: 'Statistik wird geladen…',
    staleTitle: 'Aggregierte Werte werden aktualisiert',
    staleReason:
      'Die aggregierten Ansichten haben ihr Aktualisierungsbudget überschritten, deshalb liefert der Server keine veralteten Zahlen. Bitte später erneut versuchen.'
  },
  empty: {
    noResultOverview: 'In diesem Zeitraum gibt es keine Sitzungen. Wählen Sie einen anderen Berichtszeitraum.',
    noResultUserRanking:
      'In diesem Zeitraum hat niemand eine Sitzung begonnen. Wählen Sie einen anderen Zeitraum oder entfernen Sie den Projektfilter.',
    filteredUserRanking:
      'Keine Sitzungsdatensätze passen zu den aktuellen Filtern. Entfernen Sie den Projektfilter, um alle Personen zu sehen.',
    noResultUserDetail:
      'Diese Person hat im gewählten Zeitraum keine Sitzungsdatensätze. Wählen Sie einen anderen Zeitraum.',
    noResultUserProjects:
      'Diese Person hat im gewählten Zeitraum keine Projektdatensätze. Wählen Sie einen anderen Zeitraum.',
    noResultProjectTasks:
      'Dieses Projekt hat im gewählten Zeitraum keine Aufgabendatensätze. Wählen Sie einen anderen Zeitraum.',
    noResultAgentRanking:
      'In diesem Zeitraum wurde kein Agent eingesetzt. Wählen Sie einen anderen Berichtszeitraum.',
    noResultModelRanking:
      'In diesem Zeitraum wurde kein Modell aufgerufen. Wählen Sie einen anderen Berichtszeitraum.',
  noResultUserModels: 'Für diese Person gibt es im gewählten Zeitraum keine Modellnutzungsdaten; versuchen Sie einen anderen Zeitraum.',
  noResultUserAPIKeys: 'Für diese Person gibt es im gewählten Zeitraum keine API-Key-Nutzungsdaten; versuchen Sie einen anderen Zeitraum.'
  },
  error: {    userRankingFailed: 'Die Personenrangliste konnte nicht geladen werden. Bitte erneut versuchen.',
    userDetailFailed: 'Die Personendetails konnten nicht geladen werden. Bitte erneut versuchen.',
    userProjectsFailed: 'Die Projektliste konnte nicht geladen werden. Bitte erneut versuchen.',
    projectTasksFailed: 'Die Aufgabenliste konnte nicht geladen werden. Bitte erneut versuchen.',
    agentRankingFailed: 'Die Agentenrangliste konnte nicht geladen werden. Bitte erneut versuchen.',
    modelRankingFailed: 'Die Modellrangliste konnte nicht geladen werden. Bitte erneut versuchen.',
  userModelsFailed: 'Die Modellnutzung konnte nicht geladen werden. Bitte erneut versuchen.',
  userAPIKeysFailed: 'Die API-Key-Nutzung konnte nicht geladen werden. Bitte erneut versuchen.'
  }
  }

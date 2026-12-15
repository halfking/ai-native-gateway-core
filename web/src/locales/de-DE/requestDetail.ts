// requestDetail.ts — Texte für die T9-Anfrage-/Session-Detailansicht (components/detail/*.vue)
// Umfasst 8 Panels: RequestOverviewPanel / UnifiedRequestSessionDrawer /
// SessionTurnsSyncPane / CompressionRedactionPanel /
// ConversationMessagesPanel / RequestWaterfallPanel /
// MultimodalAttachmentsPanel / FlowTimingPanel
export default {
  // — RequestOverviewPanel —
  overview: {
    inFlight: 'In Bearbeitung',
    persisted: 'Persistiert',
    chips: {
      piiScrubbed: 'PII entfernt',
      thisTurnPii: 'PII in dieser Runde entfernt',
      sensitivity: 'Sensitivitätsprüfung',
      auditScore: 'Audit {score}',
    },
    thisTurn: 'Q&A dieser Runde',
    viewFullConversation: 'Vollständige Konversation anzeigen',
    userLabel: 'Benutzer',
    assistantLabel: 'Assistent',
    expand: 'Vollständig ausklappen',
    source: {
      memory: 'Im Speicher',
      file: 'Lokale Datei',
      requestLogs: 'Anfrage-Ledger',
      sessionTurns: 'Sitzungs-Instanzen',
      liveStream: 'Live-Stream',
    },
    labels: {
      requestId: 'Anfrage-ID',
      requestTime: 'Anfragezeit',
      status: 'Status',
      latency: 'Latenz',
      tenant: 'Tenant',
      success: 'Success',
      clientModel: 'Client-Modell',
      canonicalModel: 'Outbound-/Canonical-Modell',
      provider: 'Anbieter',
      credential: 'Credential',
      session: 'Session',
      sessionTitle: 'Sitzungstitel',
      taskId: 'Aufgaben-ID',
      endUser: 'End User',
      token: 'Token',
      total: 'Gesamt',
      cache: 'Cache',
      costCredits: 'Cost / Credits',
      security: 'Sicherheit / Schwärzung',
      finishReason: 'finish_reason',
    },
  },
  // — UnifiedRequestSessionDrawer —
  drawer: {
    notFound: 'Anfragedetails nicht gefunden',
    openInNewTab: 'Anfrage {id} in neuem Tab öffnen',
    title: 'Anfrage- / Session-Details',
    single: 'Einzelanfrage',
    turns: 'Session-Runden',
    openFullPage: 'Ganze Seite öffnen',
    close: 'Schließen',
    loading: 'Wird geladen…',
    tabs: {
      overview: 'Übersicht',
      chat: 'Gespräch',
      flow: 'Flow',
      compress: 'Komprimierung & Maskierung',
      routing: 'Routing',
      raw: 'Roh-JSON',
    },
    filterSessions: 'Sessions filtern',
  },
  // — SessionTurnsSyncPane —
  turns: {
    viewLabel: 'Rundenansicht',
    rawTree: 'Rohbaum',
    truncatedHint: 'Nur ein Teil der Runden wird angezeigt (großer Datensatz, Liste abgeschnitten)',
    empty: 'Keine Konversationsdaten',
    badgeReply: 'Antworten {count}',
    collapse: 'Einklappen',
    expand: 'Ausklappen',
    allTurns: 'Alle Runden',
    onlyThisTurn: 'Nur diese Runde #{number}',
    emptyHint: '(keine Nachrichten)',
    loading: 'Runden werden geladen…',
    facet: {
      integrated: 'Integriert',
      system: 'System',
      user: 'Benutzer',
      tool: 'Tool',
      assistant: 'Modell',
      children: 'Unteranfragen',
      compress: 'Komprimierung',
      security: 'Sicherheitsmaskierung',
    },
    mappedToLogs: 'Zugeordnet zu Anfrageprotokollen:',
    openSingle: 'Im Einzelanfragemodus öffnen',
    noChildren: 'Keine Unteranfragen',
    switchHint: 'Wechseln Sie in den „Einzelanfrage"-Modus und auf den Tab „Komprimierung & Maskierung", um den Drei-Stufen-Vergleich zu sehen.',
    noFacetMessages: '(keine {facet}-Nachrichten)',
  },
  // — CompressionRedactionPanel —
  compress: {
    title: 'Sensitivitäts- / Platzhalter-Treffer',
    source: 'Quelle: {src}',
    loading: 'Treffer werden geladen…',
    empty: 'Keine Platzhalter-Treffer in dieser Session (möglicherweise abgelaufen oder keine Maskierung ausgelöst).',
    headers: {
      placeholder: 'Platzhalter',
      kind: 'Typ',
      index: 'Index',
      maskedValue: 'Maskierter Wert',
      inRequest: 'In Anfrage',
    },
    yes: 'Ja',
    dash: '—',
    diffLoading: 'Komprimierungs-/Maskierungsvergleich wird geladen…',
    stageOriginal: 'Original',
    stageCompressed: 'Komprimiert',
    stageRedacted: 'Sicherheit/Maskierung',
    originalOnlyAdmin: 'Der Originaltext ist nur für Super-Administratoren sichtbar. Aktuell werden die komprimierten und maskierten Inhalte angezeigt.',
    coversRange: 'Deckt die Runden {start}–{end} ab',
    noSessionId: 'Keine Session-ID; nur der Request / Outbound / Response-Fallback dieser Anfrage wird angezeigt.',
    sendLabel: 'Senden',
    receiveLabel: 'Empfangen',
  },
  // — ConversationMessagesPanel —
  conversation: {
    noReply: '(keine Antwort)',
    allFilter: 'Alle',
    mediaHint: 'Medien {count}',
    toolCall: 'Tool-Aufrufe:',
    noMessages: '(keine Nachrichten)',
    // ★ 2026-11-02：正文没落库时的中性空态（不是「无消息」）。
    bodyUnavailable: 'Für diese Anfrage wurde kein Body erfasst (Body nicht gespeichert – das bedeutet nicht, dass die Anfrage kein Gespräch hatte)',
    assistantReply: '[Assistentenantwort]',
    collapse: 'Einklappen',
    expand: 'Ausklappen',
  },
  // — MultimodalAttachmentsPanel —
  attachments: {
    loading: 'Anhang-Metadaten werden geladen…',
    total: '{count} Elemente',
    byType: {
      image: '· Bild {n}',
      audio: '· Audio {n}',
      video: '· Video {n}',
      file: '· Datei {n}',
    },
    allFilter: 'Alle',
    empty: 'Keine Bilder / Audio / Video im Anfrage-Body oder in den persistierten Anhängen gefunden.',
    openOrDownload: 'Öffnen / Herunterladen',
    noPreviewUrl: 'Keine Vorschau-URL',
    kindLabel: {
      image: 'Bild',
      audio: 'Audio',
      video: 'Video',
      file: 'Datei',
    },
  },
  // — RequestWaterfallPanel —
  waterfall: {
    loading: 'Dispatch-Waterfall wird geladen…',
    stageHeader: 'T0–T9-Phasen',
    cols: {
      stage: 'Phase',
      duration: 'Dauer',
      source: 'Quelle',
    },
    syntheticTag: 'Synthetisch',
    measuredTag: 'Gemessen',
    empty: 'Noch keine Waterfall-Zeitachse (die Anfrage hat den Dispatch-Ring möglicherweise noch nicht erreicht oder die DB enthält kein T0).',
    noAttempts: 'Keine Attempts aufgezeichnet.',
  },
  // — FlowTimingPanel —
  flow: {
    loading: 'Flow wird geladen…',
    total: 'Gesamt',
    status: 'Status {value}',
    failedAt: 'Fehlgeschlagen bei {stage}',
    source: 'Quelle {src}',
    inProgress: 'in_progress',
    viewWaterfall: 'Dispatch-Waterfall anzeigen',
    viewRoutingRetry: 'Routing-Wiederholung anzeigen',
    empty: 'Keine Link-Ereignisse',
    noData: 'Keine Flow-Daten',
    observationDegraded: 'Einige Flow-Beobachtungen sind eingeschränkt',
    diagram: {
      ariaLabel: 'Anfrageverarbeitungsablauf', trackLabel: 'Sequenz der Flow-Ereignisse',
      event: 'Flow-Ereignis', noData: 'Kein beobachtbarer Flow', noEvents: 'Keine Flow-Ereignisse',
      flags: { compression: 'Komprimierung', retry: 'Wiederholung', nodeSwitch: 'Knotenwechsel', degraded: 'Beobachtung eingeschränkt' },
      evidenceLabel: 'Routing- und Waterfall-Nachweise', evidenceTitle: 'Beobachtete Versuche', waterfallAttempt: 'Waterfall-Versuch #{number}', noDetails: 'Keine weiteren Details', degraded: 'Beobachtung eingeschränkt',
      lanesLabel: 'Anfrageversuch-Spuren', lanesTitle: 'Beobachtete Journey-Versuche', attemptLane: 'Versuch #{number}', sourceJourney: 'Journey-Quelle', waterfallLabel: 'Waterfall-Phasenbalken', waterfallTitle: 'Waterfall-Phasenbalken', lastAttemptSemantics: 'Anfrageweite Zeit; T5–T9 können den letzten Versuch widerspiegeln', synthesizedBars: 'Synthetische Phasen zeigen fehlende Zeitstempel (eingeschränkte Beobachtung).', requestTimeline: 'Anfragezeitachse',
      legend: { success: 'Erfolg', failed: 'Fehlgeschlagen/Timeout', special: 'Komprimierung, Wiederholung, Knotenwechsel' }
    },
  },
  // — Allgemeine Platzhalter —
 // — Subtask 3 (handoff §5): body_status two-state banners —
  // Quelle: turns[].body_status von /api/admin/sessions/detail — nicht
  // /snapshot (dort gibt es keine turns) und nicht die /turns-Liste
  // (nur Metadaten).
  bodyStatus: {
    // Quelle: turns[].body_status von /api/admin/sessions/detail (nicht
    // /snapshot — dort gibt es keine Turns). Das Backend sendet nur
    // available | unavailable, nie dropped: es gibt keine
    // Aufbewahrungs-Einstellung für session_bodies und keinen Task, der
    // dessen Zeilen löscht. Siehe CONTRACT in admin/body_status.go.
    unavailableTitle: 'Einige Turns haben keinen Anfrage-/Antworttext',
    unavailableBody: 'Für diese Turns wurde kein Text erfasst (die Funktion ist dort deaktiviert, oder der Turn hatte schlicht keinen Inhalt). Zusammenfassungen, Kennzahlen und Token-Verbrauch sind nicht betroffen.',
    affectedTurns: 'Betroffene Turns: {list}',
    dismiss: 'Verstanden',
    consentOffTitle: 'Aufzeichnung des Sitzungstexts ist aus',
    consentOffBody: 'Für diesen Mandanten ist die Aufzeichnung von Sitzungstexten deaktiviert: Turn-Texte, Zusammenfassungen und Forensik-Inhalte sind nicht verfügbar; Token-Verbrauch und Abrechnung sind nicht betroffen. Wird der Text benötigt, bitten Sie einen Administrator, die Aufzeichnung für diesen Mandanten zu aktivieren.',
    consentOffInline: 'Aufzeichnung ist aus; Texte und Zusammenfassungen sind nicht verfügbar',

  },
}

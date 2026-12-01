// German locale for SubjectModelPolicyPanel (org/user Modellzugriffskontrolle)
export default {
  title: 'Modellzugriffskontrolle',
  scopeOrg: 'Org',
  scopeUser: 'Benutzer',
  hint: 'Richtlinien auf Organisationsebene gelten für alle Mitglieder der Organisation; Richtlinien auf Benutzerebene nur für diesen Benutzer. mode=deny Blacklist (nur die gelisteten Modelle verweigern); mode=allow Whitelist (nur die gelisteten Modelle erlauben, leere Liste = alle erlauben).',
  showDeleted: 'Gelöschte anzeigen',
  addButton: '+ Kontrolliertes Modell hinzufügen',
  loading: 'Lädt…',

  table: {
    canonicalName: 'canonical_name',
    mode: 'mode',
    reason: 'reason',
    createdBy: 'created_by',
    createdAt: 'created_at',
    deletedAt: 'deleted_at',
    actions: 'Aktionen',
  },

  actions: {
    softDelete: 'Vorläufig löschen',
    restore: 'Wiederherstellen',
  },

  empty: 'Keine Richtlinien (alle Modelle standardmäßig erlaubt)',

  batch: {
    selectedCount: '{count} Richtlinien ausgewählt',
    deleteSelected: 'Auswahl stapelweise löschen',
    clearSelection: 'Auswahl aufheben',
    selectAll: 'Alle auswählen (ohne gelöschte)',
    deleting: 'Wird gelöscht…',
  },

  dialog: {
    title: 'Kontrolliertes Modell hinzufügen',
    hint: 'Wählen Sie mehrere Modelle aus dem Katalog für die Stapelhinzufügung; Modelle, die nicht im Katalog sind, können Sie unten manuell eingeben.',
    pickModels: 'Modelle auswählen',
    pickPlaceholder: 'Klicken, um aus dem Modellkatalog zu wählen (Mehrfachauswahl)…',
    pickTitle: 'Zu kontrollierende Modelle wählen',
    pickedCount: '{count} zum Hinzufügen ausgewählt',
    pickedAllCovered: 'Alle ausgewählten Modelle sind bereits erfasst — nichts Neues hinzuzufügen',
    mode: 'Richtlinienmodus',
    modeDenyHint: 'deny=Blacklist: nur die gelisteten Modelle werden verweigert',
    modeAllowHint: 'allow=Whitelist: nur die gelisteten Modelle werden erlaubt (leere Liste = alle erlaubt)',
    canonicalName: 'Manuelle Eingabe',
    canonicalNamePlaceholder: 'z.B. minimax-m3',
    reason: 'reason',
    reasonPlaceholder: 'Optional, z.B. Kostenkontrolle',
    cancel: 'Abbrechen',
    submit: 'Senden',
    submitting: 'Wird gesendet…',
  },

  confirm: {
    softDelete: 'Richtlinie {name} vorläufig löschen bestätigen? (Wiederherstellbar)',
    batchDeleteCount: '{count} Modelle ausgewählt',
  },

  error: {
    loadFailed: 'Die Modellrichtlinien konnten nicht geladen werden. Bitte erneut versuchen.',
    canonicalNameRequired: 'Wählen Sie oben ein Modell oder geben Sie canonical_name manuell ein',
    createFailed: 'Die Modellrichtlinie konnte nicht erstellt werden. Bitte erneut versuchen.',
    deleteFailed: 'Die Modellrichtlinie konnte nicht gelöscht werden. Bitte erneut versuchen.',
    restoreFailed: 'Die Modellrichtlinie konnte nicht wiederhergestellt werden. Bitte erneut versuchen.',
    batchPartialFailed: 'Einige Vorgänge sind fehlgeschlagen: {detail}',
  },
}

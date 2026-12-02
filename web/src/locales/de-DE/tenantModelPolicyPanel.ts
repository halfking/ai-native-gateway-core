// German locale for TenantModelPolicyPanel
export default {
  title: 'Modellzugriffskontrolle',
  hint: 'Hier konfigurierte Modelle werden für alle API-Schlüssel unter diesem Mandanten abgelehnt (403 model_forbidden). Leere Tabelle = keine Einschränkungen für diesen Mandanten (Standard). model="auto" Pfad unterliegt nicht der Zugriffskontrolle.',
  showDeleted: 'Gelöschte anzeigen',
  addButton: '+ Verweigerte Modell hinzufügen',
  loading: 'Lädt…',

  table: {
    canonicalName: 'canonical_name',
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

  audit: {
    title: 'Überwachungsprotokoll',
    recent: 'Letzte {count} Einträge',
    headers: {
      ts: 'ts',
      action: 'action',
      canonicalName: 'canonical_name',
      actor: 'actor',
      reason: 'reason',
    },
    actionLabels: {
      insert: 'Erstellen',
      update: 'Aktualisieren',
      delete: 'Vorläufig löschen',
      undelete: 'Wiederherstellen',
    },
  },

  dialog: {
    title: 'Verweigerte Modell hinzufügen',
    hint: 'Wählen Sie mehrere Modelle aus dem Katalog für die Stapelhinzufügung; Modelle, die nicht im Katalog sind, können Sie unten manuell eingeben (muss mit models_canonical Tabelle übereinstimmen).',
    pickModels: 'Modelle auswählen',
    pickPlaceholder: 'Klicken, um aus dem Modellkatalog zu wählen (Mehrfachauswahl)…',
    pickTitle: 'Zu verweigernde Modelle wählen',
    pickedCount: '{count} zum Hinzufügen ausgewählt',
    pickedAllCovered: 'Alle ausgewählten Modelle sind bereits erfasst — nichts Neues hinzuzufügen',
    canonicalName: 'Manuelle Eingabe',
    canonicalNamePlaceholder: 'z.B. minimax-m3',
    checkButton: 'Validieren',
    checkSuccess: '✓ In models_canonical gefunden (family={family}, modality={modality})',
    checkWarning: '⚠ Dieser canonical_name ist nicht in models_canonical (Schreiben weiterhin erlaubt, defensive Kontrolle)',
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

  batch: {
    selectedCount: '{count} Richtlinien ausgewählt',
    deleteSelected: 'Auswahl stapelweise löschen',
    clearSelection: 'Auswahl aufheben',
    selectAll: 'Alle auswählen (ohne gelöschte)',
    deleting: 'Wird gelöscht…',
  },

  error: {
    loadFailed: 'Modellrichtlinie des Mandanten konnte nicht geladen werden. Bitte erneut versuchen.',
    checkFailed: 'Validierung konnte nicht abgeschlossen werden. Bitte erneut versuchen.',
    canonicalNameRequired: 'Wählen Sie oben ein Modell oder geben Sie canonical_name manuell ein',
    createFailed: 'Modellrichtlinie des Mandanten konnte nicht erstellt werden. Bitte erneut versuchen.',
    deleteFailed: 'Modellrichtlinie des Mandanten konnte nicht gelöscht werden. Bitte erneut versuchen.',
    restoreFailed: 'Modellrichtlinie des Mandanten konnte nicht wiederhergestellt werden. Bitte erneut versuchen.',
    batchPartialFailed: 'Einige Vorgänge sind fehlgeschlagen: {detail}',
  },
}

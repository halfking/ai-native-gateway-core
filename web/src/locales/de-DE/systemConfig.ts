// systemConfig.ts — Copy for the unified system configuration page (/admin/system-config).
// Namespace: title / desc / tabs / loadFailed / env.
// ★ Four tabs: timezone / environment variables / authentication (native to this page)
//   + runtime settings (embeds the legacy SettingsView: 11 config categories,
//   basic-settings panel, search, detail editor, rollback).
// ★ env namespace (2026-12-05 sensitive-value round): the env tab now shows which
//   environment file each value comes from (real path + line), whether it can be
//   edited in place, and lets a super administrator reveal a masked value.
export default {
  title: 'Systemkonfiguration',
  desc: 'Zeitzone, Umgebungsvariablen, Authentifizierung und Laufzeit-Einstellungen an einem Ort verwalten',
  tabs: {
    timezone: 'Zeitzone',
    env: 'Umgebungsvariablen',
    auth: 'Authentifizierung',
    runtime: 'Laufzeit-Einstellungen',
  },
  loadFailed: 'Systemkonfiguration konnte nicht geladen werden. Es werden nur Laufzeit-Einstellungen angezeigt.',
  env: {
    title: 'Umgebungsvariablen',
    total: 'insgesamt {count} Einträge',
    desc: 'Die Deployment-Konfiguration wird schreibgeschützt angezeigt. Geheimnisse sind maskiert; Superadministratoren können sie aufdecken und sehen, in welcher Umgebungsdatei jeder Wert steht.',
    sensitiveGroup: 'Sensible Konfiguration',
    sensitiveBadge: 'Sensitiv',
    unset: 'Nicht gesetzt',
    reveal: 'Aufdecken',
    hide: 'Verbergen',
    revealing: 'Wird aufgedeckt…',
    source: 'Ablageort',
    sourceUnknown: 'In dieser Installation nicht gefunden',
    ssot: 'Wahrheitsquelle',
    managedBy: 'Verwaltet von',
    directWriteOk: 'Direkt änderbar',
    directWriteBlocked: 'Nicht direkt änderbar',
    reason: 'Warum das hier nicht geht',
    remediation: 'Richtiger Änderungsweg',
    effectiveAfter: 'Wirksam ab',
    effectiveRestart: 'nach Neustart des Dienstes',
    effectiveDeploy: 'nach dem nächsten Deployment',
    newValue: 'Neuer Wert',
    newValuePlaceholder: 'Bitte den neuen Wert dieser Umgebungsvariable eingeben',
    writeTargets: 'Folgende Dateien werden geschrieben',
    writeNotice: 'Die Umgebungsdatei wird an Ort und Stelle geändert, davor wird eine Sicherungskopie angelegt. Der laufende Prozess behält den alten Wert; der Dienst muss neu gestartet werden.',
    actionUpdated: 'die bestehende Zeile wird ersetzt',
    actionAppended: 'eine neue Zeile wird angehängt',
    preview: 'Vorschau',
    previewing: 'Vorschau läuft…',
    applying: 'Wird geschrieben…',
    applied: 'Geschrieben nach {where}. Wirksam {effective}.',
    valueRequired: 'Bitte zuerst einen neuen Wert eingeben',
    footer: 'Umgebungsvariablen liefert der Deployment-Prozess. Eine Änderung greift erst nach einem Neustart des Dienstes und kann beim nächsten Deployment überschrieben werden.',
    categories: {
      database: 'Datenbank',
      redis: 'Redis-Speicher',
      storage: 'Ablage',
      server: 'Serverkonfiguration',
      auth: 'Authentifizierung',
    },
  },
  billingWindowQuota: {
  },
}

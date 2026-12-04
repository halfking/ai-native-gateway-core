// systemConfig.ts — System configuration page (/admin/system-config) copy.
// Namespace: title / desc / tabs / loadFailed.
// ★ Four tabs: timezone / environment variables / authentication (native to this
//   page) + runtime settings (embeds the legacy SettingsView: 11 config categories,
//   basic-settings panel, search, detail editor, rollback).
export default {
  title: 'System Configuration',
  desc: 'Manage timezone, environment variables, authentication and runtime settings in one place',
  tabs: {
    timezone: 'Timezone',
    env: 'Environment Variables',
    auth: 'Authentication',
    runtime: 'Runtime Settings',
  },
  loadFailed: 'Failed to load system configuration data. Only runtime settings are shown.',
}

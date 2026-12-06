// systemConfig.ts — System configuration page (/admin/system-config) copy.
// Namespace: title / desc / tabs / loadFailed / env.
// ★ Four tabs: timezone / environment variables / authentication (native to this
//   page) + runtime settings (embeds the legacy SettingsView: 11 config categories,
//   basic-settings panel, search, detail editor, rollback).
// ★ env namespace (2026-12-05 sensitive-value round): the env tab now shows where
//   each value is configured (real file + line), whether it can be edited in place,
//   and lets a super administrator reveal a masked value.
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
  env: {
    title: 'Environment variables',
    total: '{count} items in total',
    desc: 'Deployment configuration is listed read-only. Sensitive values are masked; super administrators can reveal them and see which environment file each value comes from.',
    sensitiveGroup: 'Sensitive configuration',
    sensitiveBadge: 'Sensitive',
    unset: 'Not set',
    reveal: 'Reveal',
    hide: 'Hide',
    revealing: 'Revealing…',
    source: 'Location',
    sourceUnknown: 'Not located in this deployment',
    ssot: 'Source of truth',
    managedBy: 'Managed by',
    directWriteOk: 'Direct edit allowed',
    directWriteBlocked: 'Direct edit not allowed',
    reason: 'Why it cannot be edited here',
    remediation: 'How to correct it',
    effectiveAfter: 'Takes effect',
    effectiveRestart: 'after the service restarts',
    effectiveDeploy: 'after the next deployment',
    newValue: 'New value',
    newValuePlaceholder: 'Enter the new value for this environment variable',
    writeTargets: 'Files that will be written',
    writeNotice: 'The environment file is edited in place, with a backup taken first. The running process still holds the old value, so restart the service to pick it up.',
    actionUpdated: 'the existing line will be replaced',
    actionAppended: 'a new line will be appended',
    preview: 'Preview',
    previewing: 'Previewing…',
    applying: 'Writing…',
    applied: 'Written to {where}. It takes effect {effective}.',
    valueRequired: 'Enter a new value first',
    footer: 'Environment variables are supplied by the deployment. A change only takes effect after the service restarts, and the next deployment may overwrite it.',
    categories: {
      database: 'Database',
      redis: 'Redis',
      storage: 'Storage',
      server: 'Server',
      auth: 'Authentication',
    },
  },
  billingWindowQuota: {
  },
}

// systemConfig.ts — Copy for the unified system configuration page (/admin/system-config).
// Namespace: title / desc / tabs / loadFailed.
// ★ Four tabs: timezone / environment variables / authentication (native to this page)
//   + runtime settings (embeds the legacy SettingsView: 11 config categories,
//   basic-settings panel, search, detail editor, rollback).
export default {
  title: 'إعدادات النظام',
  desc: 'إدارة المنطقة الزمنية ومتغيرات البيئة والمصادقة وإعدادات وقت التشغيل من مكان واحد',
  tabs: {
    timezone: 'المنطقة الزمنية',
    env: 'متغيرات البيئة',
    auth: 'المصادقة',
    runtime: 'إعدادات وقت التشغيل',
  },
  loadFailed: 'تعذر تحميل بيانات إعدادات النظام. يتم عرض إعدادات وقت التشغيل فقط.',
}

// systemConfig.ts — Copy for the unified system configuration page (/admin/system-config).
// Namespace: title / desc / tabs / loadFailed / env.
// ★ Four tabs: timezone / environment variables / authentication (native to this page)
//   + runtime settings (embeds the legacy SettingsView: 11 config categories,
//   basic-settings panel, search, detail editor, rollback).
// ★ env namespace (2026-12-05 sensitive-value round): the env tab now shows which
//   environment file each value comes from (real path + line), whether it can be
//   edited in place, and lets a super administrator reveal a masked value.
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
  env: {
    title: 'متغيرات البيئة',
    total: '{count} عنصرًا في المجموع',
    desc: 'يُعرض إعداد النشر للقراءة فقط. القيم الحساسة مُقنَّعة؛ ويستطيع المدير العام كشفها ومعرفة ملف البيئة الذي تُعرَّف فيه كل قيمة.',
    sensitiveGroup: 'الإعداد الحساس',
    sensitiveBadge: 'حساس',
    unset: 'غير محدد',
    reveal: 'كشف',
    hide: 'إخفاء',
    revealing: 'جارٍ الكشف…',
    source: 'الموقع',
    sourceUnknown: 'غير معروف في هذا التثبيت',
    ssot: 'مصدر الحقيقة',
    managedBy: 'يديره',
    directWriteOk: 'التعديل المباشر مسموح',
    directWriteBlocked: 'التعديل المباشر غير مسموح',
    reason: 'سبب هذا القيد',
    remediation: 'طريقة التصحيح الصحيحة',
    effectiveAfter: 'يسري المفعول',
    effectiveRestart: 'بعد إعادة تشغيل الخدمة',
    effectiveDeploy: 'بعد النشر التالي',
    newValue: 'القيمة الجديدة',
    newValuePlaceholder: 'أدخل القيمة الجديدة لهذا المتغير',
    writeTargets: 'الملفات التي ستُكتب',
    writeNotice: 'يُعدَّل ملف البيئة في مكانه مع حفظ نسخة احتياطية قبل ذلك. لا تزال العملية الجارية تحمل القيمة القديمة، لذا أعد تشغيل الخدمة.',
    actionUpdated: 'سيُستبدل السطر الموجود',
    actionAppended: 'سيُضاف سطر جديد',
    preview: 'معاينة',
    previewing: 'جارٍ إنشاء المعاينة…',
    applying: 'جارٍ الكتابة…',
    applied: 'كُتب في {where}. يسري المفعول {effective}.',
    valueRequired: 'أدخل قيمة جديدة أولًا',
    footer: 'توفّر متغيرات البيئة عملية النشر. لا تسري التغييرات إلا بعد إعادة تشغيل الخدمة، وقد يطمسها النشر التالي.',
    categories: {
      database: 'قاعدة البيانات',
      redis: 'ذاكرة Redis المؤقتة',
      storage: 'التخزين',
      server: 'الخادم',
      auth: 'المصادقة',
    },
  },
  billingWindowQuota: {
  },
}

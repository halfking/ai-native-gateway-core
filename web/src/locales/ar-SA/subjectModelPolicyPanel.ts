// Arabic locale for SubjectModelPolicyPanel (التحكم في الوصول إلى النماذج org/user)
export default {
  title: 'التحكم في الوصول إلى النماذج',
  scopeOrg: 'المؤسسة',
  scopeUser: '[REDACTED:account]',
  hint: 'تنطبق السياسات على مستوى المؤسسة على جميع أعضائها؛ وتنطبق السياسات على مستوى المستخدم على هذا المستخدم فقط. mode=deny قائمة سوداء (رفض النماذج المدرجة فقط)؛ mode=allow قائمة بيضاء (السماح بالنماذج المدرجة فقط، القائمة الفارغة = السماح للجميع).',
  showDeleted: 'إظهار المحذوفات',
  addButton: '+ إضافة نموذج مُتحكَّم به',
  loading: 'جارٍ التحميل…',

  table: {
    canonicalName: 'canonical_name',
    mode: 'mode',
    reason: 'reason',
    createdBy: 'created_by',
    createdAt: 'created_at',
    deletedAt: 'deleted_at',
    actions: 'الإجراءات',
  },

  actions: {
    softDelete: 'حذف منطقي',
    restore: 'استعادة',
  },

  empty: 'لا توجد سياسات (جميع النماذج مسموح بها افتراضيًا)',

  batch: {
    selectedCount: 'تم اختيار {count} سياسة',
    deleteSelected: 'حذف المحدد',
    clearSelection: 'مسح التحديد',
    selectAll: 'تحديد الكل (باستثناء المحذوفات)',
    deleting: 'جارٍ الحذف…',
  },

  dialog: {
    title: 'إضافة نموذج مُتحكَّم به',
    hint: 'اختر عدة نماذج من الكتالوج لإضافتها دفعة واحدة؛ النماذج غير الموجودة في الكتالوج يمكن إدخالها يدويًا أدناه.',
    pickModels: 'اختيار النماذج',
    pickPlaceholder: 'انقر للاختيار من كتالوج النماذج (تحديد متعدد)…',
    pickTitle: 'اختيار النماذج المراد التحكم بها',
    pickedCount: 'تم اختيار {count} للإضافة',
    pickedAllCovered: 'جميع النماذج المختارة مغطاة بالفعل — لا يوجد شيء جديد لإضافته',
    mode: 'وضع السياسة',
    modeDenyHint: 'deny=قائمة سوداء: رفض النماذج المدرجة فقط',
    modeAllowHint: 'allow=قائمة بيضاء: السماح بالنماذج المدرجة فقط (القائمة الفارغة = السماح للجميع)',
    canonicalName: 'إدخال يدوي',
    canonicalNamePlaceholder: 'مثال: minimax-m3',
    reason: 'reason',
    reasonPlaceholder: 'اختياري، مثال: التحكم في التكاليف',
    cancel: 'إلغاء',
    submit: 'إرسال',
    submitting: 'جارٍ الإرسال…',
  },

  confirm: {
    softDelete: 'تأكيد الحذف المنطقي للسياسة {name}؟ (قابل للاستعادة)',
    batchDeleteCount: 'تم اختيار {count} نموذجًا',
  },

  error: {
    loadFailed: 'تعذّر تحميل سياسات النماذج. أعد المحاولة.',
    canonicalNameRequired: 'اختر نموذجًا أعلاه أو أدخل canonical_name يدويًا',
    createFailed: 'تعذّر إنشاء سياسة النماذج. أعد المحاولة.',
    deleteFailed: 'تعذّر حذف سياسة النماذج. أعد المحاولة.',
    restoreFailed: 'تعذّرت استعادة سياسة النماذج. أعد المحاولة.',
    batchPartialFailed: 'فشلت بعض العمليات: {detail}',
  },
}

export default {
  orgUsersSubtitle: 'Organization users window quota',
  balance: 'Balance',
  limit: 'Limit',
  utilization: 'Utilization',

  title: 'إدارة حصة النافذة',
  
  button: {
    config: 'تكوين الحصص',
    reset: 'إعادة تعيين',
  },
  
  chart: {
    dailyCredits: 'الاستخدام اليومي لآخر 7 أيام',
    used: 'المستخدم',
    limit: 'حد الحصة',
    remaining: 'المتبقي',
    status: 'الحالة',
    utilization: 'معدل الاستخدام',
    period: 'فترة النافذة',
    timeRemaining: 'الوقت المتبقي',
  },
  
  label: {
    tenant: 'المستأجر',
    limitCredits: 'حد الحصة (ائتمانات)',
    overagePolicy: 'سياسة الإفراط',
    period: 'فترة النافذة',
    used: 'المستخدم',
  },
  
  placeholder: {
    limitCredits: 'أدخل حد الحصة',
    overagePolicy: 'حدد سياسة الإفراط',
  },
  
  policy: {
    bill: {
      label: 'الفواتير (متابعة الخدمة والفاتورة)',
    },
    warn: {
      label: 'تحذير (السماح بالإفراط مع التسجيل)',
    },
    block: {
      label: 'حظر (رفض الطلبات)',
    },
  },
  
  status: {
    unlimited: 'غير محدود',
    normal: 'عادي',
    nearLimit: 'قريب من الحد',
    overlimit: 'تجاوز الحد',
  },
  
  text: {
    unlimited: 'غير محدود',
    expired: 'انتهت صلاحيته',
    modified: 'معدل',
  },
  
  hint: {
    zeroUnlimited: 'ضع 0 لتكون بدون حد',
  },
  
  unit: {
    credits: 'ائتمانات',
  },
  
  dialog: {
    confirmSave: 'هل تريد تأكيد حفظ إعدادات حصة النافذة؟',
    confirmCancel: 'لديك تغييرات غير محفوظة. هل تريد تأكيد الإلغاء؟',
    confirmReset: 'هل تريد تأكيد إعادة تعيين الإعدادات الافتراضية؟ لا يمكن التراجع عن هذا الإجراء.',
  },
  
  message: {
    saveSuccess: 'تم الحفظ بنجاح',
    noChanges: 'لم يتم إجراء أي تغييرات',
  },
  
  error: {
    tenantRequired: 'يرجى اختيار مستأجر أولاً',
    notTokenPlanMode: "المستأجر الحالي لم يقم بتفعيل وضع الفواتير token_plan ولا يمكنه استخدام ميزات حصة النافذة",
    saveFailed: 'فشل الحفظ',
    invalidLimit: 'يجب أن يكون حد حصة {window} أكبر من أو يساوي 0',
    invalidPolicy: 'سياسة إفراط {window} غير صحيحة، يرجى تحديد سياسة صحيحة',
    notTokenPlanModeWithMode: 'المستأجر الحالي في وضع الفوترة {mode} ولا يمكنه استخدام ميزات حصة النافذة',
    usageLoadFailed: 'تعذّر تحميل استخدام حصة النافذة. أعد المحاولة.',
  },
  
  note: {
    configApplies: 'تصبح الإعدادات نافذة المفعول فوراً، مما يؤثر على جميع الطلبات باستخدام مفاتيح API لهذا المستأجر',
    overagePolicies: 'وصف سياسة الإفراط: الفواتير=الفواتير والمتابعة، التحذير=السماح والتسجيل، الحظر=رفض الطلبات',
  },
  window: {
    fiveHour: 'نافذة 5 ساعات',
    weekly: 'نافذة أسبوعية',
    monthly: 'نافذة شهرية',
  },
};

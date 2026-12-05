export default {
  orgUsersSubtitle: 'Organization users window quota',
  balance: 'Balance',
  limit: 'Limit',
  utilization: 'Utilization',

  title: 'إدارة حصة النافذة',
  
  button: {
    reset: 'إعادة تعيين',
  },
  
  chart: {
    used: 'المستخدم',
    limit: 'حد الحصة',
    remaining: 'المتبقي',
    status: 'الحالة',
    utilization: 'معدل الاستخدام',
    period: 'فترة النافذة',
    timeRemaining: 'الوقت المتبقي',
  },
  
  label: {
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
    notTokenPlanMode: "لم يقم المستأجر الحالي بتمكين وضع الفوترة token_plan (الوضع: {mode}) ولا يمكنه استخدام ميزات حصة النافذة",
    saveFailed: 'فشل الحفظ',
    invalidLimit: "يجب أن يكون حد حصة {window} أكبر من أو يساوي 0",
    invalidPolicy: "سياسة التجاوز {window} غير صالحة، يرجى تحديد سياسة صالحة",
  },
  
  note: {
    configApplies: 'تصبح الإعدادات نافذة المفعول فوراً، مما يؤثر على جميع الطلبات باستخدام مفاتيح API لهذا المستأجر',
    overagePolicies: 'وصف سياسة الإفراط: الفواتير=الفواتير والمتابعة، التحذير=السماح والتسجيل، الحظر=رفض الطلبات',
  },
};

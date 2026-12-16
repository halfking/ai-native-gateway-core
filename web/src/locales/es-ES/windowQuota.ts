export default {
  orgUsersSubtitle: 'Organization users window quota',
  balance: 'Balance',
  limit: 'Limit',
  utilization: 'Utilization',

  title: 'Gestión de cuotas de ventana',
  
  button: {
    config: 'Configurar cuotas',
    reset: 'Restablecer',
  },
  
  chart: {
    dailyCredits: 'Uso diario de los últimos 7 días',
    used: 'Usado',
    limit: 'Límite de cuota',
    remaining: 'Restante',
    status: 'Estado',
    utilization: 'Utilización',
    period: 'Período de ventana',
    timeRemaining: 'Tiempo restante',
  },
  
  label: {
    tenant: 'Inquilino',
    limitCredits: 'Límite de cuota (créditos)',
    overagePolicy: 'Política de exceso',
    period: 'Períodode ventana',
   used: 'Usado',
  },
  
  placeholder: {
    limitCredits: 'Ingrese el límite de cuota',
    overagePolicy: 'Seleccione una política de exceso',
  },
  
  policy: {
    bill: {
      label: 'Facturar (continuar servicio y cobrar)',
    },
    warn: {
      label: 'Advertir (permitir exceso pero registrar)',
    },
    block: {
      label: 'Bloquear (rechazar solicitudes)',
    },
  },
  
  status: {
    unlimited: 'Ilimitado',
    normal: 'Normal',
    nearLimit: 'Cerca del límite',
    overlimit: 'Excedido',
  },
  
  text: {
    unlimited: 'Ilimitado',
    expired: 'Expirado',
    modified: 'Modificado',
  },
  
  hint: {
    zeroUnlimited: 'Establecera 0 para ilimitado',
  },
  
  unit: {
    credits: 'créditos',
  },
  
  dialog: {
    confirmSave: '¿Confirmar guardar la configuración de cuota de ventana?',
    confirmCancel:'Tiene cambios sin guardar. ¿Confirmar cancelar?',
    confirmReset: '¿Confirmar restablecer a la configuración predeterminada? Esta acción no sepuede deshacer.',
  },
  
  message: {
    saveSuccess: 'Guardado exitosamente',
    noChanges: 'No hay cambios',
  },
  
  error: {
    tenantRequired: 'Selecciona primero un inquilino',
    notTokenPlanMode: "El inquilino actual no ha activado el modo de facturación token_plan y no puede usar las funciones de cuota de ventana",
    saveFailed: 'Error al guardar',
    invalidLimit: 'El límite de cuota de {window} debe ser mayor o igual que 0',
    invalidPolicy: 'La política de exceso de {window} no es válida, seleccione una política válida',
    notTokenPlanModeWithMode: 'El inquilino actual está en el modo de facturación {mode} y no puede usar las funciones de cuota por ventana',
    usageLoadFailed: 'No se pudo cargar el uso de la cuota de ventana. Vuelva a intentarlo.',
  },
  
  note: {
    configApplies: 'La configuración se aplica inmediatamente, afectando todas las solicitudes que usan las claves API de este inquilino',
    overagePolicies: 'Descripción de política de exceso:facturar=facturar y continuar servicio, advertir=permitir exceso y registrar, bloquear=rechazar solicitudes',
  },
  window: {
    fiveHour: 'Ventana de 5 horas',
    weekly: 'Ventana semanal',
    monthly: 'Ventana mensual',
  },
};

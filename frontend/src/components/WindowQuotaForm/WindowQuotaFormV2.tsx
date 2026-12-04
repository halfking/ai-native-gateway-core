import React, { useState, useCallback, useEffect } from 'react';
import { useForm } from 'react-hook-form';
import { useTranslation } from 'react-i18next';
import axios from 'axios';
import { ConfirmDialog } from '../ConfirmDialog';
import { QuotaPreview } from '../QuotaPreview';

/**
 * WindowQuotaForm - 窗口配额编辑表单组件 (改进版)
 * 
 * Week 2 Day 2: 添加确认对话框和实时预览
 * 
 * 新增功能:
 * - 删除确认对话框
 * - 实时预览配额使用情况
 * - 改进的错误提示
 * - 更完善的样式
 */

// 类型定义
export type WindowKind = 'five_hour' | 'weekly' | 'monthly';
export type OveragePolicy = 'warn' | 'block' | 'bill';

export interface WindowQuotaConfig {
  window: WindowKind;
  limit_credits: number;
  overage_policy: OveragePolicy;
}

export interface WindowQuotaFormData {
  tenant_id:string;
  window_quotas: WindowQuotaConfig[];
}

interface WindowQuotaFormProps {
  tenantId: string;
  initialData?: WindowQuotaFormData;
  onSuccess?: (data: WindowQuotaFormData) => void;
  onError?: (error: string) => void;
  showPreview?: boolean; // 是否显示实时预览
}

/**
 * 增强的表单验证规则
 */
const validateWindowQuota = (quota: WindowQuotaConfig): string[] => {
  const errors: string[] = [];
  
  // 验证 limit_credits
  if (quota.limit_credits <= 0) {
    errors.push('Limit must be greater than 0');
  }
  if (quota.limit_credits > Number.MAX_SAFE_INTEGER) {
    errors.push('Limit value is too large');
  }
  // 新增：合理性检查
  if (quota.limit_credits < 100000) {
    errors.push('Warning: Limit is very low (<100K tokens)');
  }
  
  // 验证 window
  if (!['five_hour', 'weekly', 'monthly'].includes(quota.window)) {
    errors.push('Invalid window type');
  }
  
  // 验证 overage_policy
  if (!['warn', 'block', 'bill'].includes(quota.overage_policy)) {
    errors.push('Invalidoverage policy');
  }
  
  return errors;
};

/**
 * API 调用函数
 */
const fetchWindowQuotaConfig = async (tenantId: string): Promise<WindowQuotaFormData> => {
  const response = await axios.get(`/api/v1/tenants/${tenantId}/window-quota`);
  return response.data;
};

const saveWindowQuotaConfig = async (data: WindowQuotaFormData): Promise<void> => {
  await axios.put(`/api/v1/tenants/${data.tenant_id}/window-quota`, {
    window_quotas: data.window_quotas,
  });
};

// 模拟获取使用数据 (实际应从 API 获取)
const fetchUsageData = async (tenantId: string): Promise<Record<string,number>> => {
  // TODO: 实际实现应调用 API
  return {
    five_hour: 750000,
    weekly: 3200000,
    monthly: 12000000,
  };
};

/**
 * WindowQuotaForm 主组件 (改进版)
 */
export const WindowQuotaFormV2: React.FC<WindowQuotaFormProps> = ({
  tenantId,
  initialData,
  onSuccess,
  onError,
  showPreview = true,
}) => {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [quotas, setQuotas]= useState<WindowQuotaConfig[]>(
    initialData?.window_quotas || []
  );
  const [usageData, setUsageData] = useState<Record<string, number>>({});
  const [validationErrors, setValidationErrors] = useState<string[]>([]);
  const [successMessage, setSuccessMessage] = useState<string>('');
  
  // 确认对话框状态
  const [confirmDialog, setConfirmDialog] = useState<{
open: boolean;
    index: number;
    quota: WindowQuotaConfig | null;
  }>({
    open: false,
    index: -1,
    quota: null,
  });

  const { handleSubmit, formState: { errors }, reset } = useForm({
    defaultValues: {
      window_quotas: quotas,
    },
  });

  // 初始化加载数据
  useEffect(() => {
   if (initialData) {
setQuotas(initialData.window_quotas);
      reset({ window_quotas: initialData.window_quotas });
    } else {
setLoading(true);
      Promise.all([
        fetchWindowQuotaConfig(tenantId),
  showPreview ? fetchUsageData(tenantId) : Promise.resolve({}),
      ])
        .then(([configData, usage]) => {
     setQuotas(configData.window_quotas);
     setUsageData(usage);
   reset({ window_quotas: configData.window_quotas });
        })
        .catch((error) => {
  console.error('Failed to load data:', error);
   setValidationErrors([error.message]);
        })
        .finally(() => setLoading(false));
    }
  }, [tenantId, initialData, reset, showPreview]);

  // 添加新的窗口配额
  const handleAddQuota = useCallback(() => {
    const newQuota: WindowQuotaConfig = {
      window: 'five_hour',
      limit_credits: 1000000,
      overage_policy: 'warn',
    };
    setQuotas([...quotas,newQuota]);
    setSuccessMessage('');
    setValidationErrors([]);
  }, [quotas]);

  // 显示删除确认对话框
  const handleRemoveQuotaClick =useCallback((index: number) => {
    setConfirmDialog({
     open: true,
index,
      quota: quotas[index],
    });
  }, [quotas]);

  // 确认删除
  const handleConfirmRemove = useCallback(() => {
    if (confirmDialog.index >= 0) {
     setQuotas(quotas.filter((_, i) => i !== confirmDialog.index));
     setSuccessMessage('');
      setValidationErrors([]);
    }
setConfirmDialog({ open: false, index: -1, quota: null });
  }, [quotas, confirmDialog.index]);

  // 取消删除
  const handleCancelRemove = useCallback(() => {
   setConfirmDialog({ open: false, index: -1, quota: null});
  }, []);

  // 更新窗口配额
  const handleUpdateQuota = useCallback(
   (index: number, field: keyof WindowQuotaConfig,value: any) => {
    const updated = [...quotas];
      updated[index] = {
        ...updated[index],
        [field]: value,
     };
      setQuotas(updated);
     setSuccessMessage('');
      setValidationErrors([]);
    },
    [quotas]
  );

  // 表单提交
  const onSubmit = async (data: any) => {
    // 清空之前的消息
    setSuccessMessage('');
    setValidationErrors([]);

    // 验证所有配额
const allErrors: string[] = [];
    quotas.forEach((quota, idx) => {
  const quotaErrors = validateWindowQuota(quota);
     allErrors.push(...quotaErrors.map((e) => `${t(`windowQuota.${quota.window}`)}: ${e}`));
    });

    if (allErrors.length > 0) {
      setValidationErrors(allErrors);
return;
    }

   setLoading(true);
    try {
      await saveWindowQuotaConfig({
   tenant_id: tenantId,
 window_quotas: quotas,
      });
setSuccessMessage(t('common.saveSuccess'));
      onSuccess?.({
        tenant_id:tenantId,
        window_quotas: quotas,
     });
    } catch (error: any) {
  setValidationErrors([error.message]);
     onError?.(error.message);
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="max-w-6xl mx-auto space-y-6">
    {/* 标题 */}
      <div className="bg-white p-6 rounded-lg shadow-sm">
        <h2 className="text-2xl font-bold text-gray-900 mb-2">
        {t('windowQuota.title')}
        </h2>
        <p className="text-gray-600">{t('windowQuota.description')}</p>
    </div>

    <form onSubmit={handleSubmit(onSubmit)} className="space-y-6">
        {/* 租户 ID 显示 */}
        <div className="bg-white p-6 rounded-lg shadow-sm">
        <label className="block text-sm font-medium text-gray-700 mb-2">
    {t('windowQuota.tenantId')}
          </label>
         <div className="p-3 bg-gray-50 border border-gray-300 rounded-md text-gray-900 font-mono">
          {tenantId}
   </div>
      </div>

        {/* 成功/错误消息 */}
        {successMessage && (
   <div className="bg-green-50 border border-green-200 rounded-lg p-4 text-green-700">
   <div className="flex items-center gap-2">
      <svg className="w-5 h-5" fill="currentColor" viewBox="0 0 20 20">
  <path
     fillRule="evenodd"
    d="M10 18a8 8 0 100-16 8 8 0 000 16zm3.707-9.293a1 1 0 00-1.414-1.414L9 10.586 7.707 9.293a1 1 0 00-1.414 1.414l2 2a1 1 0 001.414 0l4-4z"
    clipRule="evenodd"
         />
       </svg>
       <span className="font-medium">{successMessage}</span>
     </div>
          </div>
 )}

 {validationErrors.length > 0 && (
          <div className="bg-red-50 border border-red-200 rounded-lg p-4">
     <div className="flex items-start gap-2">
       <svg className="w-5 h-5 text-red-500 mt-0.5" fill="currentColor" viewBox="0 0 20 20">
         <path
    fillRule="evenodd"
    d="M10 18a8 8 0 100-16 8 8 0 000 16zM8.707 7.293a1 1 0 00-1.414 1.414L8.586 10l-1.293 1.293a1 1 0 101.414 1.414L10 11.414l1.293 1.293a1 1 0 001.414-1.414L11.414 10l1.293-1.293a1 1 0 00-1.414-1.414L10 8.586 8.707 7.293z"
    clipRule="evenodd"
  />
       </svg>
       <div className="flex-1">
  <p className="font-semibold text-red-700 mb-2">{t('common.validationErrors')}</p>
         <ul className="list-disc list-inside text-red-600 space-y-1">
    {validationErrors.map((error, idx) => (
      <li key={idx}>{error}</li>
    ))}
         </ul>
       </div>
     </div>
   </div>
        )}

        <div className="grid grid-cols-1 lg:grid-cols-2 gap-6">
   {/* 左侧: 表单 */}
          <div className="bg-white p-6 rounded-lg shadow-sm space-y-4">
            <h3 className="text-lg font-semibold text-gray-900">
       {t('windowQuota.quotas')}
     </h3>

     {quotas.length === 0 ? (
       <div className="bg-gray-50 p-8 rounded-lg text-center">
         <p className="text-gray-500 mb-4">{t('windowQuota.noQuotas')}</p>
  <button
     type="button"
     onClick={handleAddQuota}
    className="px-4 py-2 bg-blue-600 text-white rounded-md hover:bg-blue-700"
         >
    {t('windowQuota.addFirstQuota')}
         </button>
       </div>
     ) : (
<div className="space-y-4">
         {quotas.map((quota, index) => (
    <div
      key={index}
      className="border-2 border-gray-200 rounded-lg p-4 space-y-3 hover:border-blue-300 transition-colors"
    >
      {/* 窗口类型选择 */}
      <div>
        <label className="block text-sm font-medium text-gray-700 mb-1">
          {t('windowQuota.window')}
        </label>
        <select
   value={quota.window}
          onChange={(e) =>
      handleUpdateQuota(index, 'window', e.target.value as WindowKind)
          }
      className="w-full p-2 border border-gray-300 rounded-md focus:ring-2 focus:ring-blue-500 focus:border-transparent"
        >
   <option value="five_hour">{t('windowQuota.fiveHour')}</option>
   <option value="weekly">{t('windowQuota.weekly')}</option>
   <option value="monthly">{t('windowQuota.monthly')}</option>
        </select>
      </div>

      {/* 配额限制输入 */}
      <div>
        <label className="block text-sm font-medium text-gray-700 mb-1">
          {t('windowQuota.limitCredits')}
        </label>
 <input
          type="number"
          value={quota.limit_credits}
   onChange={(e) =>
     handleUpdateQuota(
       index,
       'limit_credits',
parseInt(e.target.value) || 0
     )
   }
    min="1"
    step="100000"
     className="w-full p-2 border border-gray-300 rounded-md focus:ring-2 focus:ring-blue-500 focus:border-transparent"
        />
        <p className="text-xs text-gray-500 mt-1">
   ≈ {(quota.limit_credits / 1000000).toFixed(2)}M tokens
        </p>
      </div>

      {/* 超额策略选择 */}
      <div>
        <label className="block text-sm font-medium text-gray-700 mb-1">
   {t('windowQuota.overagePolicy')}
 </label>
        <select
   value={quota.overage_policy}
   onChange={(e) =>
     handleUpdateQuota(
       index,
       'overage_policy',
e.target.value as OveragePolicy
     )
   }
   className="w-full p-2 border border-gray-300 rounded-md focus:ring-2 focus:ring-blue-500 focus:border-transparent"
 >
   <option value="warn">{t('windowQuota.warn')}</option>
          <option value="block">{t('windowQuota.block')}</option>
   <option value="bill">{t('windowQuota.bill')}</option>
        </select>
      </div>

      {/* 删除按钮 */}
      <button
        type="button"
        onClick={() => handleRemoveQuotaClick(index)}
 className="w-full mt-2 px-4 py-2 bg-red-50 text-red-600 rounded-md hover:bg-red-100 transition-colors font-medium"
>
        {t('windowQuota.remove')}
      </button>
    </div>
         ))}

  {/* 添加按钮 */}
  <button
    type="button"
    onClick={handleAddQuota}
    className="w-full px-4 py-2 border-2 border-dashed border-gray-300 text-gray-600 rounded-md hover:border-blue-400 hover:text-blue-600 transition-colors"
  >
    + {t('windowQuota.addQuota')}
         </button>
       </div>
     )}
   </div>

   {/* 右侧: 实时预览 */}
   {showPreview && (
     <div className="bg-white p-6 rounded-lg shadow-sm">
       <QuotaPreview quotas={quotas} usageData={usageData} />
     </div>
          )}
        </div>

        {/* 提交按钮 */}
 <div className="bg-white p-6 rounded-lg shadow-sm flex gap-3">
          <button
      type="submit"
     disabled={loading || quotas.length === 0}
      className="flex-1 px-6 py-3 bg-blue-600 text-white rounded-md hover:bg-blue-700 disabled:bg-gray-400 disabled:cursor-not-allowed transition-colors font-medium"
          >
     {loading ? t('common.saving') : t('common.save')}
   </button>
   <button
     type="button"
     onClick={() => reset()}
      disabled={loading}
     className="flex-1 px-6 py-3 bg-gray-200 text-gray-700 rounded-md hover:bg-gray-300 disabled:opacity-50 transition-colors font-medium"
   >
     {t('common.reset')}
   </button>
        </div>
      </form>

      {/* 确认对话框 */}
      <ConfirmDialog
    open={confirmDialog.open}
        title={t('windowQuota.confirmRemoveTitle')}
message={
   confirmDialog.quota
            ? t('windowQuota.confirmRemoveMessage', {
  window: t(`windowQuota.${confirmDialog.quota.window}`),
       })
     : ''
        }
        onConfirm={handleConfirmRemove}
 onCancel={handleCancelRemove}
        variant="danger"
      />
    </div>
  );
};

export default WindowQuotaFormV2;

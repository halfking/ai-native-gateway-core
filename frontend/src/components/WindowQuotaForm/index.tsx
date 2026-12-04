import React, { useState, useCallback, useEffect } from 'react';
import { useForm, Controller } from 'react-hook-form';
import { useTranslation } from 'react-i18next';
import axios from 'axios';

/**
 * WindowQuotaForm - 窗口配额编辑表单组件
 * 
 * Week 2 Day 1-3: 前端管理台开发
 * 目标: 允许用户配置租户的窗口配额
 * 
 * 功能:
 * - 支持创建/编辑窗口配额
 * - 实时验证
 * - API 集成
 * - 国际化支持 (8 语种)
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
  tenant_id: string;
  window_quotas: WindowQuotaConfig[];
}

interface WindowQuotaFormProps {
  tenantId: string;
  initialData?: WindowQuotaFormData;
  onSuccess?: (data: WindowQuotaFormData) => void;
  onError?: (error: string) => void;
}

/**
 * 表单验证规则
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
  
  // 验证 window
  if (!['five_hour', 'weekly', 'monthly'].includes(quota.window)) {
    errors.push('Invalid window type');
  }
  
  // 验证 overage_policy
  if (!['warn', 'block', 'bill'].includes(quota.overage_policy)) {
    errors.push('Invalid overage policy');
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

/**
 * WindowQuotaForm 主组件
 */
export const WindowQuotaForm: React.FC<WindowQuotaFormProps> = ({
  tenantId,
  initialData,
  onSuccess,
  onError,
}) => {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [quotas, setQuotas] = useState<WindowQuotaConfig[]>(
    initialData?.window_quotas || []
  );
  
  const { control, handleSubmit, formState: { errors }, reset } = useForm({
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
      // 加载现有配置
      setLoading(true);
      fetchWindowQuotaConfig(tenantId)
        .then((data) => {
          setQuotas(data.window_quotas);
          reset({ window_quotas: data.window_quotas });
        })
 .catch((error) => {
          console.error('Failed to load window quota config:', error);
          onError?.(error.message);
        })
        .finally(() => setLoading(false));
    }
  }, [tenantId, initialData, reset, onError]);

  // 添加新的窗口配额
  const handleAddQuota = useCallback(() => {
    const newQuota: WindowQuotaConfig = {
      window: 'five_hour',
      limit_credits: 1000000,
      overage_policy: 'warn',
    };
    setQuotas([...quotas, newQuota]);
  }, [quotas]);

  // 删除窗口配额
  const handleRemoveQuota = useCallback((index: number) => {
    setQuotas(quotas.filter((_, i) => i !== index));
  }, [quotas]);

  // 更新窗口配额
  const handleUpdateQuota = useCallback(
    (index: number, field: keyof WindowQuotaConfig, value: any) => {
      const updated = [...quotas];
      updated[index] = {
 ...updated[index],
 [field]: value,
      };
      setQuotas(updated);
    },
    [quotas]
  );

  // 表单提交
  const onSubmit = async (data: any) => {
    // 验证所有配额
    const allErrors: string[] = [];
    quotas.forEach((quota, idx) => {
      const quotaErrors = validateWindowQuota(quota);
      allErrors.push(...quotaErrors.map((e) => `Quota ${idx}: ${e}`));
    });

    if (allErrors.length > 0) {
      onError?.(allErrors.join('; '));
      return;
    }

    setLoading(true);
    try {
      await saveWindowQuotaConfig({
        tenant_id: tenantId,
        window_quotas: quotas,
      });
      onSuccess?.({
        tenant_id: tenantId,
 window_quotas: quotas,
      });
    } catch (error: any) {
      onError?.(error.message);
    } finally {
      setLoading(false);
    }
  };

  return (
    <form onSubmit={handleSubmit(onSubmit)} className="space-y-6">
      <div>
        <h2 className="text-2xl font-bold mb-4">{t('windowQuota.title')}</h2>
        <p className="text-gray-600 mb-6">{t('windowQuota.description')}</p>
      </div>

      {/* 租户 ID 显示 */}
      <div className="bg-gray-50 p-4 rounded-lg">
 <label className="block text-sm font-medium text-gray-700">
          {t('windowQuota.tenantId')}
        </label>
        <div className="mt-1 p-2 bg-white border border-gray-300 rounded-md text-gray-900">
   {tenantId}
 </div>
      </div>

      {/* 窗口配额列表 */}
      <div className="space-y-4">
 <h3 className="text-lg font-semibold">{t('windowQuota.quotas')}</h3>

        {quotas.length === 0 ? (
   <p className="text-gray-500 text-center py-4">
            {t('windowQuota.noQuotas')}
   </p>
        ) : (
          quotas.map((quota, index) => (
     <div key={index} className="border border-gray-300 rounded-lg p-4 space-y-3">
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
        parseInt(e.target.value)
      )
    }
    min="1"
    className="w-full p-2 border border-gray-300 rounded-md focus:ring-2 focus:ring-blue-500 focus:border-transparent"
         />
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
         onClick={() => handleRemoveQuota(index)}
         className="w-full mt-2 px-4 py-2 bg-red-50 text-red-600 rounded-md hover:bg-red-100 transition-colors"
>
         {t('windowQuota.remove')}
       </button>
            </div>
   ))
 )}
      </div>

      {/* 添加按钮 */}
      <button
 type="button"
        onClick={handleAddQuota}
        className="px-4 py-2 bg-blue-50 text-blue-600 rounded-md hover:bg-blue-100 transition-colors"
      >
        {t('windowQuota.addQuota')}
      </button>

      {/* 提交按钮 */}
      <div className="flex gap-3 pt-4">
        <button
          type="submit"
   disabled={loading}
          className="flex-1 px-4 py-2 bg-blue-600 text-white rounded-md hover:bg-blue-700 disabled:bg-gray-400 transition-colors"
        >
   {loading ? t('common.saving') : t('common.save')}
        </button>
        <button
   type="button"
   onClick={() => reset()}
   className="flex-1 px-4 py-2 bg-gray-200 text-gray-700 rounded-md hover:bg-gray-300 transition-colors"
 >
   {t('common.reset')}
 </button>
      </div>

      {/* 错误消息 */}
      {Object.keys(errors).length > 0 && (
        <div className="bg-red-50 border border-red-200 rounded-md p-4 text-red-700">
   <p className="font-semibold">{t('common.error')}</p>
          <ul className="list-disc list-inside mt-2">
     {Object.entries(errors).map(([key, error]: any) => (
       <li key={key}>{error.message}</li>
     ))}
          </ul>
 </div>
      )}
    </form>
  );
};

export default WindowQuotaForm;

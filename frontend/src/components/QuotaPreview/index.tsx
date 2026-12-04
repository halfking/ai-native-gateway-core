import React, { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { WindowQuotaConfig } from '../WindowQuotaForm';

/**
 * QuotaPreview - 实时预览组件
 * 
 * Week 2 Day 2: 显示窗口配额的使用情况
 * 
 * 功能:
 * - 显示每个配额的进度条
 * - 显示剩余配额
 * - 显示使用百分比
 * - 实时更新
 */

interface QuotaPreviewProps {
  quotas: WindowQuotaConfig[];
  usageData?: Record<string, number>; // { window: used_tokens }
}

const getUsagePercentage = (used: number, limit: number): number => {
  return Math.min(Math.round((used / limit) * 100), 100);
};

const getStatusColor = (percentage: number): string => {
  if (percentage >= 90) return 'bg-red-500';
  if (percentage >= 80) return 'bg-yellow-500';
  if (percentage >= 50) return 'bg-blue-500';
  return 'bg-green-500';
};

const getStatusBgColor = (percentage: number): string => {
  if (percentage >= 90) return 'bg-red-50';
  if (percentage >= 80) return 'bg-yellow-50';
  if (percentage >= 50) return 'bg-blue-50';
  return 'bg-green-50';
};

export const QuotaPreview: React.FC<QuotaPreviewProps> = ({
  quotas,
  usageData = {},
}) => {
  const { t } = useTranslation();

  const previewData = useMemo(() => {
    return quotas.map((quota) => {
      const used = usageData[quota.window] || 0;
      const percentage = getUsagePercentage(used, quota.limit_credits);
      const remaining = Math.max(0, quota.limit_credits - used);

      return {
        ...quota,
        used,
        percentage,
        remaining,
        statusColor: getStatusColor(percentage),
        statusBgColor: getStatusBgColor(percentage),
      };
    });
  }, [quotas, usageData]);

  if (previewData.length === 0) {
    return (
      <div className="bg-gray-50 p-4 rounded-lg text-center text-gray-500">
        {t('common.noData')}
      </div>
    );
  }

  return (
    <div className="space-y-4">
      <h3 className="text-lg font-semibold text-gray-900">
        {t('windowQuota.preview')}
      </h3>

      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        {previewData.map((data, index) => (
   <div
     key={index}
     className={`p-4 rounded-lg border ${data.statusBgColor}`}
   >
     {/* 标题 */}
     <div className="flex justify-between items-start mb-2">
<h4 className="font-semibold text-gray-900">
  {t(`windowQuota.${data.window}`)}
       </h4>
       <span className="text-sm font-medium text-gray-600">
         {data.percentage}%
       </span>
     </div>

     {/* 进度条 */}
     <div className="w-full bg-gray-200 rounded-full h-2 overflow-hidden mb-3">
       <div
  className={`h-full ${data.statusColor} transition-all duration-300`}
         style={{ width: `${data.percentage}%` }}
       />
            </div>

     {/* 统计信息 */}
     <div className="text-sm text-gray-600 space-y-1">
       <div className="flex justify-between">
         <span>{t('windowQuota.usedTokens')}:</span>
  <span className="font-medium">
           {(data.used / 1000000).toFixed(2)}M
  </span>
       </div>
       <div className="flex justify-between">
  <span>{t('windowQuota.remainingTokens')}:</span>
         <span className="font-medium">
           {(data.remaining / 1000000).toFixed(2)}M
  </span>
       </div>
       <div className="flex justify-between">
         <span>{t('windowQuota.limitTokens')}:</span>
         <span className="font-medium">
    {(data.limit_credits / 1000000).toFixed(2)}M
  </span>
       </div>
     </div>

     {/* 策略标签 */}
     <div className="mt-3 flex gap-2">
       <span className="inline-block px-2 py-1 bg-white rounded text-xs font-medium text-gray-700">
  {t(`windowQuota.${data.overage_policy}`)}
       </span>
     </div>
   </div>
        ))}
      </div>
    </div>
  );
};

export default QuotaPreview;

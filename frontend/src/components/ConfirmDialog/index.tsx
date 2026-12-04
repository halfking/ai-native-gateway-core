import React from 'react';
import { useTranslation } from 'react-i18next';

/**
 * ConfirmDialog - 确认对话框组件
 * 
 * Week 2 Day 2: 用于删除配额等危险操作的二次确认
 * 
 * 功能:
 * - 显示确认消息
 * - 自定义标题和内容
 * - 确认/取消按钮
 * - 危险操作样式
 */

export interface ConfirmDialogProps {
  open: boolean;
  title: string;
  message: string;
  confirmText?: string;
  cancelText?: string;
  onConfirm: () => void;
  onCancel: () => void;
  variant?: 'danger' | 'warning' | 'info';
}

export const ConfirmDialog: React.FC<ConfirmDialogProps> = ({
  open,
title,
message,
  confirmText,
  cancelText,
  onConfirm,
  onCancel,
  variant = 'danger',
}) => {
  const {t } = useTranslation();

  if (!open) return null;

  const variantStyles = {
    danger: {
bg: 'bg-red-50',
      border: 'border-red-200',
     text: 'text-red-900',
      button: 'bg-red-600hover:bg-red-700',
    },
    warning: {
      bg: 'bg-yellow-50',
     border: 'border-yellow-200',
      text: 'text-yellow-900',
      button: 'bg-yellow-600 hover:bg-yellow-700',
    },
    info: {
      bg: 'bg-blue-50',
 border: 'border-blue-200',
      text: 'text-blue-900',
button:'bg-blue-600 hover:bg-blue-700',
    },
  };

  const styles = variantStyles[variant];

  return (
    <div className="fixedinset-0 z-50 flex items-center justify-center">
    {/* 遮罩层 */}
      <div
  className="absolute inset-0bg-black bg-opacity-50"
        onClick={onCancel}
      />

      {/* 对话框 */}
      <div className="relative z-10 max-w-md w-full mx-4 bg-white rounded-lg shadow-xl">
      <div className={`p-6 ${styles.bg} border-b ${styles.border}rounded-t-lg`}>
         <h3 className={`text-lg font-semibold ${styles.text}`}>{title}</h3>
       </div>

       <div className="p-6">
   <p className="text-gray-700">{message}</p>
 </div>

      <div className="p-6 bg-gray-50 rounded-b-lg flex gap-3 justify-end">
   <button
     type="button"
     onClick={onCancel}
     className="px-4 py-2 bg-white border border-gray-300 text-gray-700 rounded-md hover:bg-gray-50 transition-colors"
   >
     {cancelText|| t('common.cancel')}
          </button>
          <button
     type="button"
   onClick={onConfirm}
className={`px-4 py-2 text-white rounded-md transition-colors ${styles.button}`}
    >
    {confirmText || t('common.confirm')}
          </button>
        </div>
     </div>
   </div>
  );
};

export default ConfirmDialog;

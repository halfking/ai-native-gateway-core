import React from 'react';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { vi } from 'vitest';
import WindowQuotaForm, { WindowQuotaFormData } from './index';

/**
 * WindowQuotaForm 单元测试
 * 
 * 测试范围:
 * 1. 表单基本渲染
 * 2. 表单字段验证
 * 3. API 集成
 * 4. 用户交互
 */

// Mock react-i18next
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en' },
  }),
}));

// Mock axios
vi.mock('axios', () => {
  const module = vi.importActual('axios');
  return {
    default: {
      get: vi.fn(),
      put: vi.fn(),
    },
  };
});

import axios from 'axios';

describe('WindowQuotaForm', () => {
  const mockTenantId = 'test-tenant-123';
  const mockInitialData: WindowQuotaFormData = {
    tenant_id: mockTenantId,
    window_quotas: [
      {
        window: 'five_hour',
 limit_credits: 1000000,
        overage_policy: 'warn',
      },
      {
 window: 'weekly',
 limit_credits: 5000000,
        overage_policy: 'block',
      },
    ],
  };

  beforeEach(() => {
    vi.clearAllMocks();
  });

  describe('基本渲染', () => {
    it('应该正确渲染表单', () => {
      render(
        <WindowQuotaForm
   tenantId={mockTenantId}
   initialData={mockInitialData}
 />
      );

      expect(screen.getByText('windowQuota.title')).toBeInTheDocument();
      // 组件把 tenantId 作为只读 div 展示（非 input），按文本断言
      expect(screen.getByText(mockTenantId)).toBeInTheDocument();
    });

    it('应该显示所有初始配额', () => {
      render(
        <WindowQuotaForm
          tenantId={mockTenantId}
          initialData={mockInitialData}
        />
      );

      // 检查两个配额是否都显示
      const inputs = screen.getAllByDisplayValue('1000000');
      expect(inputs.length).toBeGreaterThan(0);
    });

    it('没有初始数据时应显示"无配额"消息', () => {
      render(
 <WindowQuotaForm
   tenantId={mockTenantId}
   initialData={{
     tenant_id: mockTenantId,
     window_quotas: [],
          }}
        />
      );

      expect(screen.getByText('windowQuota.noQuotas')).toBeInTheDocument();
    });
  });

  describe('表单交互', () => {
    it('应该能添加新配额', async () => {
      const user = userEvent.setup();
      render(
 <WindowQuotaForm
   tenantId={mockTenantId}
   initialData={{
     tenant_id: mockTenantId,
     window_quotas: [],
          }}
        />
      );

      const addButton = screen.getByText('windowQuota.addQuota');
      await user.click(addButton);

      // 添加后应该有表单元素出现；select 的 displayValue 匹配的是选中 option
      // 的文本（非 value），测试 mock t 为恒等 ⇒ 文本即 windowQuota.fiveHour
      expect(screen.getByDisplayValue('windowQuota.fiveHour')).toBeInTheDocument();
    });

    it('应该能删除配额', async () => {
      const user = userEvent.setup();
      const { rerender } = render(
        <WindowQuotaForm
          tenantId={mockTenantId}
          initialData={mockInitialData}
        />
      );

      const removeButtons = screen.getAllByText('windowQuota.remove');
      await user.click(removeButtons[0]);

      // 检查配额已被删除（通过计数验证）
      const updatedRemoveButtons = screen.queryAllByText('windowQuota.remove');
      expect(updatedRemoveButtons.length).toBeLessThan(removeButtons.length);
    });

    it('应该能更新窗口类型', async () => {
      const user = userEvent.setup();
      render(
        <WindowQuotaForm
   tenantId={mockTenantId}
   initialData={mockInitialData}
 />
      );

      // RTL 对 select 的 displayValue 匹配选中 option 的文本（非 value）：
      // mock t 恒等 ⇒ 文本即 windowQuota.fiveHour / windowQuota.weekly
      const windowSelects = screen.getAllByDisplayValue('windowQuota.fiveHour');
      await user.selectOptions(windowSelects[0], 'weekly');

      // 验证选择已更改
      const weeklyOptions = screen.getAllByDisplayValue('windowQuota.weekly');
      expect(weeklyOptions.length).toBeGreaterThan(0);
    });

    it('应该能更新配额限额', async () => {
      const user = userEvent.setup();
      render(
 <WindowQuotaForm
   tenantId={mockTenantId}
   initialData={mockInitialData}
        />
      );

      const limitInputs = screen.getAllByDisplayValue('1000000');
      await user.clear(limitInputs[0]);
      await user.type(limitInputs[0], '2000000');

      expect(limitInputs[0]).toHaveValue(2000000);
    });
  });

  describe('表单验证', () => {
    it('应该验证配额限额 > 0', async () => {
      const user = userEvent.setup();
      const mockOnError = vi.fn();

      const { container } = render(
 <WindowQuotaForm
   tenantId={mockTenantId}
   initialData={{
     tenant_id: mockTenantId,
     window_quotas: [
{
         window: 'five_hour',
  limit_credits: 0, // 无效：应该 > 0
  overage_policy: 'warn',
       },
            ],
          }}
          onError={mockOnError}
        />
      );

      // jsdom 24 已实现原生约束校验：input min="1" + value 0 ⇒ rangeUnderflow，
      // 点击提交会被浏览器级拦截（submit 事件不派发，handleSubmit 不执行），
      // 组件自己的 JS 校验层收不到。绕过方式＝直接对 form 派发 submit 事件。
      fireEvent.submit(container.querySelector('form')!);

      // 由于验证失败，不应该调用 API，而应回调 onError 且消息指明限额问题
      await waitFor(() => expect(mockOnError).toHaveBeenCalled());
      expect(mockOnError).toHaveBeenCalledWith(
        expect.stringContaining('Limit must be greater than 0')
      );
    });

    it('应该验证超额策略有效性', async () => {
      const user = userEvent.setup();
      const mockOnError = vi.fn();

      render(
        <WindowQuotaForm
   tenantId={mockTenantId}
   initialData={{
     tenant_id: mockTenantId,
     window_quotas: [
       {
  window: 'five_hour',
         limit_credits: 1000000,
  overage_policy: 'invalid' as any, // 无效策略
       },
     ],
          }}
          onError={mockOnError}
 />
      );

      const saveButton = screen.getByText('common.save');
      await user.click(saveButton);

      expect(mockOnError).toHaveBeenCalled();
    });
  });

  describe('API 集成', () => {
    it('应该成功保存配额', async () => {
      const mockPutFn = vi.fn().mockResolvedValue({});
      (axios.put as any).mockImplementation(mockPutFn);

      const user = userEvent.setup();
      const mockOnSuccess = vi.fn();

      render(
        <WindowQuotaForm
          tenantId={mockTenantId}
          initialData={mockInitialData}
          onSuccess={mockOnSuccess}
        />
      );

      const saveButton = screen.getByText('common.save');
      await user.click(saveButton);

      await waitFor(() => {
        expect(mockPutFn).toHaveBeenCalledWith(
          `/api/v1/tenants/${mockTenantId}/window-quota`,
   expect.any(Object)
 );
        expect(mockOnSuccess).toHaveBeenCalled();
      });
    });

    it('应该正确处理 API 错误', async () => {
      const mockError = new Error('API 请求失败');
      const mockPutFn = vi.fn().mockRejectedValue(mockError);
      (axios.put as any).mockImplementation(mockPutFn);

      const user = userEvent.setup();
      const mockOnError = vi.fn();

      render(
 <WindowQuotaForm
   tenantId={mockTenantId}
   initialData={mockInitialData}
   onError={mockOnError}
        />
      );

      const saveButton = screen.getByText('common.save');
      await user.click(saveButton);

      await waitFor(() => {
 expect(mockOnError).toHaveBeenCalledWith(mockError.message);
      });
    });
  });

  describe('国际化', () => {
    it('应该显示国际化文本', () => {
      render(
        <WindowQuotaForm
   tenantId={mockTenantId}
   initialData={mockInitialData}
        />
      );

      expect(screen.getByText('windowQuota.title')).toBeInTheDocument();
      expect(screen.getByText('common.save')).toBeInTheDocument();
      expect(screen.getByText('common.reset')).toBeInTheDocument();
    });
  });
});

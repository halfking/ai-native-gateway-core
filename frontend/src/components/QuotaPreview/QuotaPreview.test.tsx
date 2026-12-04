import React from 'react';
import { render, screen } from '@testing-library/react';
import { vi } from 'vitest';
import { QuotaPreview } from './index';
import { WindowQuotaConfig } from '../WindowQuotaForm';

/**
 * QuotaPreview 单元测试
 * 
 * Week 2 Day 3: 实时预览组件测试
 */

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: any) => {
      if (options) {
        return key; // 简化处理
      }
      return key;
    },
    i18n: { language: 'en' },
  }),
}));

describe('QuotaPreview', () => {
  const mockQuotas: WindowQuotaConfig[] = [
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
  ];

  describe('基本渲染', () => {
    it('应该显示所有配额', () => {
      render(<QuotaPreview quotas={mockQuotas}usageData={{}} />);

      expect(screen.getByText('windowQuota.preview')).toBeInTheDocument();
     // 应该有 2 个配额卡片
      const cards = screen.getAllByText(/windowQuota\.(five_hour|weekly)/);
      expect(cards.length).toBeGreaterThanOrEqual(2);
    });

    it('无配额时应显示提示消息', () => {
      render(<QuotaPreview quotas={[]} usageData={{}} />);

     expect(screen.getByText('common.noData')).toBeInTheDocument();
    });
  });

  describe('使用率计算', () => {
    it('应该正确计算使用百分比', () => {
      const usageData = {
       five_hour: 500000, // 50%
       weekly: 4000000,   // 80%
     };

 render(<QuotaPreview quotas={mockQuotas} usageData={usageData} />);

     // 检查百分比显示
      expect(screen.getByText('50%')).toBeInTheDocument();
expect(screen.getByText('80%')).toBeInTheDocument();
    });

    it('未使用时应该显示 0%', () => {
     render(<QuotaPreview quotas={mockQuotas} usageData={{}} />);

      const percentages = screen.getAllByText('0%');
      expect(percentages.length).toBeGreaterThanOrEqual(2);
    });

    it('超额使用时应该限制为 100%', () => {
const usageData = {
   five_hour: 2000000, // 200% -> 应显示 100%
      };

      render(<QuotaPreview quotas={[mockQuotas[0]]} usageData={usageData} />);

expect(screen.getByText('100%')).toBeInTheDocument();
    });
  });

  describe('颜色编码', () => {
    it('低使用率 (<50%) 应使用绿色', () => {
     const usageData = { five_hour: 400000 }; // 40%
      const { container } = render(
<QuotaPreview quotas={[mockQuotas[0]]} usageData={usageData} />
      );

  const progressBar = container.querySelector('.bg-green-500');
      expect(progressBar).toBeInTheDocument();
    });

    it('中使用率 (50-80%) 应使用蓝色', () => {
     const usageData = { five_hour: 600000 }; // 60%
      const { container } = render(
        <QuotaPreview quotas={[mockQuotas[0]]} usageData={usageData} />
    );

 const progressBar = container.querySelector('.bg-blue-500');
      expect(progressBar).toBeInTheDocument();
    });

    it('高使用率 (80-90%) 应使用黄色', () => {
     const usageData = { five_hour: 850000 }; // 85%
      const { container } = render(
        <QuotaPreview quotas={[mockQuotas[0]]} usageData={usageData} />
    );

 const progressBar = container.querySelector('.bg-yellow-500');
 expect(progressBar).toBeInTheDocument();
    });

    it('极高使用率 (>=90%) 应使用红色', () => {
 const usageData= { five_hour: 950000 }; // 95%
  const {container } = render(
 <QuotaPreview quotas={[mockQuotas[0]]} usageData={usageData} />
      );

     const progressBar = container.querySelector('.bg-red-500');
      expect(progressBar).toBeInTheDocument();
    });
  });

  /** 取包含指定配额标题的卡片容器（标题与统计行同卡，用 toHaveTextContent 断言行内容） */
  const quotaCard = (windowKey: string): HTMLElement => {
    const heading = screen.getByText(`windowQuota.${windowKey}`);
    return heading.closest('div.rounded-lg') as HTMLElement;
  };

  describe('统计信息显示', () => {
    it('应该显示已使用 tokens', () => {
      const usageData = {five_hour: 500000 };
      render(<QuotaPreview quotas={[mockQuotas[0]]} usageData={usageData} />);

      // 500000 tokens = 0.50M；同值会同时出现在 used 与 remaining 行，按行标签定位
      const card = quotaCard('five_hour');
      expect(card).toHaveTextContent('windowQuota.usedTokens:0.50M');
    });

    it('应该显示剩余 tokens', () => {
     const usageData = { five_hour: 400000 };
      render(<QuotaPreview quotas={[mockQuotas[0]]} usageData={usageData} />);

     // 1000000 - 400000 = 600000 tokens = 0.60M；按行标签定位避免 used 行同值干扰
      const card = quotaCard('five_hour');
      expect(card).toHaveTextContent('windowQuota.remainingTokens:0.60M');
    });

    it('应该显示配额限制', () => {
 render(<QuotaPreview quotas={[mockQuotas[0]]} usageData={{}} />);

      // 1000000 tokens = 1.00M；limit 值唯一出现一次
      const card = quotaCard('five_hour');
      expect(card).toHaveTextContent('windowQuota.limitTokens:1.00M');
    });

    it('剩余 tokens 不应该为负数', () => {
 const usageData= { five_hour: 1500000 }; // 超额
      render(<QuotaPreview quotas={[mockQuotas[0]]} usageData={usageData} />);

     // 应该显示 0.00M，而不是负数
      const negativeValues = screen.queryByText(/-\d+\.\d+M/);
 expect(negativeValues).not.toBeInTheDocument();
    });
  });

  describe('策略标签', () => {
    it('应该显示超额策略', () => {
      render(<QuotaPreview quotas={mockQuotas}usageData={{}} />);

      expect(screen.getByText('windowQuota.warn')).toBeInTheDocument();
      expect(screen.getByText('windowQuota.block')).toBeInTheDocument();
    });
  });

  describe('响应式布局', () => {
    it('应该使用网格布局', () => {
const {container } = render(
        <QuotaPreview quotas={mockQuotas} usageData={{}} />
      );

  const grid = container.querySelector('.grid');
      expect(grid).toBeInTheDocument();
      expect(grid).toHaveClass('grid-cols-1');
     expect(grid).toHaveClass('md:grid-cols-2');
    });
  });

  describe('边界情况', () => {
    it('处理大数值配额', () => {
 const largeQuota: WindowQuotaConfig = {
        window: 'monthly',
        limit_credits: 1000000000, // 1B tokens
        overage_policy: 'bill',
      };

render(<QuotaPreview quotas={[largeQuota]}usageData={{}} />);

      // 1000000000 tokens = 1000.00M；按行标签在卡片内定位，避免全局歧义
      const card = quotaCard('monthly');
      expect(card).toHaveTextContent('windowQuota.limitTokens:1000.00M');
    });

    it('处理小数值配额', () => {
     const smallQuota: WindowQuotaConfig = {
        window: 'five_hour',
        limit_credits: 1000, // 1K tokens
 overage_policy: 'warn',
      };

     render(<QuotaPreview quotas={[smallQuota]} usageData={{}} />);

     // 1000 tokens = 0.00M (四舍五入)；used/remaining/limit 三行同值，按行标签定位
      const card = quotaCard('five_hour');
      expect(card).toHaveTextContent('windowQuota.limitTokens:0.00M');
    });

    it('处理多个配额 (3+)', () => {
     const threeQuotas: WindowQuotaConfig[] = [
        ...mockQuotas,
       {
   window: 'monthly',
   limit_credits: 20000000,
         overage_policy: 'bill',
       },
      ];

      render(<QuotaPreview quotas={threeQuotas} usageData={{}} />);

      // 应该显示 3 个配额卡片
const cards =screen.getAllByText(/windowQuota\./);
      expect(cards.length).toBeGreaterThanOrEqual(3);
    });
  });
});

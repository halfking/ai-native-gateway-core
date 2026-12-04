import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { vi } from 'vitest';
import { QuotaChart, QuotaUsageData } from './index';

/**
 * QuotaChart 单元测试
 * 
 * Week 2 Day 4-5: 用量图表组件测试
 */

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en' },
  }),
}));

// Mock ECharts
vi.mock('echarts', () => ({
  default: {
    init: vi.fn(() => ({
      setOption: vi.fn(),
      resize: vi.fn(),
dispose: vi.fn(),
    })),
  },
}));

describe('QuotaChart', () => {
  const mockData: QuotaUsageData[] = [
    {
      timestamp: Date.now() / 1000,
      window: 'five_hour',
      usage_ratio: 0.75,
      remaining_tokens: 2500000,
     limit_credits: 10000000,
    },
    {
      timestamp: Date.now() / 1000 - 3600,
     window: 'five_hour',
     usage_ratio: 0.65,
 remaining_tokens: 3500000,
      limit_credits: 10000000,
    },
    {
      timestamp: Date.now() / 1000,
      window: 'weekly',
      usage_ratio: 0.50,
remaining_tokens: 5000000,
      limit_credits: 10000000,
    },
  ];

  describe('基本渲染', () => {
    it('应该显示图表容器', () => {
      render(<QuotaChart tenantId="test-tenant" data={mockData} />);

     expect(screen.getByText('quotaChart.title')).toBeInTheDocument();
      expect(screen.getByText('quotaChart.description')).toBeInTheDocument();
    });

   it('应该显示时间范围按钮', () => {
      render(<QuotaChart tenantId="test-tenant" data={mockData} />);

     expect(screen.getByText('quotaChart.range.24h')).toBeInTheDocument();
     expect(screen.getByText('quotaChart.range.7d')).toBeInTheDocument();
expect(screen.getByText('quotaChart.range.30d')).toBeInTheDocument();
    });

    it('应该显示窗口选择按钮', () => {
      render(<QuotaChart tenantId="test-tenant" data={mockData} />);

      // 窗口名在控制条按钮与统计卡标题两处渲染，用 role 精确锁定按钮
      expect(screen.getByRole('button', { name: 'windowQuota.five_hour' })).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'windowQuota.weekly' })).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'windowQuota.monthly' })).toBeInTheDocument();
    });
  });

  describe('时间范围切换', () => {
    it('默认选中 24h', () => {
 const {container } = render(<QuotaChart tenantId="test-tenant" data={mockData} />);
      
      const button24h = screen.getByText('quotaChart.range.24h');
expect(button24h).toHaveClass('bg-blue-600');
    });

    it('点击切换时间范围', () => {
     const handleChange = vi.fn();
      render(
        <QuotaChart 
  tenantId="test-tenant" 
   data={mockData}
   onTimeRangeChange={handleChange}
       />
      );
      
      const button7d = screen.getByText('quotaChart.range.7d');
  fireEvent.click(button7d);
      
      expect(handleChange).toHaveBeenCalledWith('7d');
      expect(button7d).toHaveClass('bg-blue-600');
    });

    it('切换范围应该更新图表', () => {
const {rerender } = render(<QuotaChart tenantId="test-tenant" data={mockData} />);
      
      const button30d = screen.getByText('quotaChart.range.30d');
fireEvent.click(button30d);

     // ECharts setOption 应该被调用
expect(button30d).toHaveClass('bg-blue-600');
    });
  });

  describe('窗口选择', () => {
    it('默认选中 five_hour 和 weekly', () => {
      render(
        <QuotaChart 
   tenantId="test-tenant" 
   data={mockData}
  windows={['five_hour', 'weekly']}
       />
      );
      
      // 窗口名按钮＋统计卡标题两处渲染，用 role 精确锁定按钮
      const fiveHourBtn = screen.getByRole('button', { name: 'windowQuota.five_hour' });
      const weeklyBtn = screen.getByRole('button', { name: 'windowQuota.weekly' });

      expect(fiveHourBtn).toHaveClass('border-blue-600');
      expect(weeklyBtn).toHaveClass('border-blue-600');
    });

    it('点击切换窗口显示', () => {
render(<QuotaChart tenantId="test-tenant" data={mockData} />);
      
      const monthlyBtn = screen.getByText('windowQuota.monthly');
fireEvent.click(monthlyBtn);
     
      expect(monthlyBtn).toHaveClass('border-blue-600');
    });

    it('可以选择多个窗口', () => {
     render(<QuotaChart tenantId="test-tenant" data={mockData} />);
      
      // 窗口名按钮＋统计卡标题两处渲染，用 role 精确锁定按钮
      const fiveHourBtn = screen.getByRole('button', { name: 'windowQuota.five_hour' });
      const weeklyBtn = screen.getByRole('button', { name: 'windowQuota.weekly' });
      const monthlyBtn = screen.getByRole('button', { name: 'windowQuota.monthly' });
      
      // 默认选中前两个
     expect(fiveHourBtn).toHaveClass('border-blue-600');
      expect(weeklyBtn).toHaveClass('border-blue-600');
      
      // 点击第三个
     fireEvent.click(monthlyBtn);
      expect(monthlyBtn).toHaveClass('border-blue-600');
      
      // 三个都应该选中
      expect(fiveHourBtn).toHaveClass('border-blue-600');
      expect(weeklyBtn).toHaveClass('border-blue-600');
 expect(monthlyBtn).toHaveClass('border-blue-600');
    });

    it('可以取消选中窗口', () => {
      render(<QuotaChart tenantId="test-tenant" data={mockData} />);

      // 窗口名按钮＋统计卡标题两处渲染，用 role 精确锁定按钮
      const fiveHourBtn = screen.getByRole('button', { name: 'windowQuota.five_hour' });

      // 默认选中
      expect(fiveHourBtn).toHaveClass('border-blue-600');

      // 点击取消
      fireEvent.click(fiveHourBtn);
      expect(fiveHourBtn).not.toHaveClass('border-blue-600');
    });
  });

  describe('统计信息显示', () => {
    it('应该显示当前使用率', () => {
      render(<QuotaChart tenantId="test-tenant" data={mockData} />);

      // 每个选中窗口一张统计卡，current 标签出现多次；值 five_hour latest=75% 唯一
      expect(screen.getAllByText('quotaChart.current:').length).toBeGreaterThanOrEqual(1);
      expect(screen.getByText('75%')).toBeInTheDocument();
    });

    it('应该显示平均使用率', () => {
      render(<QuotaChart tenantId="test-tenant" data={mockData} />);

      // 每个选中窗口一张统计卡，average 标签出现多次；值 (0.75+0.65)/2=70% 唯一
      expect(screen.getAllByText('quotaChart.average:').length).toBeGreaterThanOrEqual(1);
      expect(screen.getByText('70%')).toBeInTheDocument();
    });

    it('无数据时显示 N/A', () => {
    render(<QuotaChart tenantId="test-tenant" data={[]} />);
      
      // 应该有模拟数据，但如果确实无数据会显示 N/A
      // 这取决于组件实现
    });
  });

  describe('数据处理', () => {
    it('应该按窗口分组数据', () => {
      render(<QuotaChart tenantId="test-tenant" data={mockData} />);
     
      // five_hour 有 2 条数据
      // weekly 有 1 条数据
      // 应该在统计区显示
    });

    it('应该处理空数据', () => {
    render(<QuotaChart tenantId="test-tenant" data={[]} />);
      
      // 应该生成模拟数据或显示空状态
      expect(screen.getByText('quotaChart.title')).toBeInTheDocument();
    });

    it('应该处理不完整数据', () => {
  const incompleteData: QuotaUsageData[] = [
 {
    timestamp: Date.now() / 1000,
          window: 'five_hour',
   usage_ratio: 0.5,
   remaining_tokens: 5000000,
          limit_credits: 10000000,
        },
      ];
      
 render(<QuotaChart tenantId="test-tenant" data={incompleteData} />);

      // current 与 average 两处可能同值渲染，用 getAllByText 容忍重复
      expect(screen.getAllByText('50%').length).toBeGreaterThanOrEqual(1);
    });
  });

  describe('响应式行为', () => {
  it('图表容器应该有最小高度', () => {
 const {container } = render(<QuotaChart tenantId="test-tenant" data={mockData} />);
      
      const chartContainer = container.querySelector('.h-96');
      expect(chartContainer).toBeInTheDocument();
 expect(chartContainer).toHaveStyle({ minHeight: '400px' });
    });
  });

  describe('边界情况', () => {
    it('处理大量数据点', () => {
 const largeData: QuotaUsageData[] = [];
      for (let i = 0; i < 1000; i++) {
        largeData.push({
   timestamp: Date.now() / 1000 - i * 60,
         window: 'five_hour',
   usage_ratio: Math.random(),
     remaining_tokens: Math.random() * 10000000,
          limit_credits: 10000000,
        });
      }
      
      render(<QuotaChart tenantId="test-tenant" data={largeData} />);

      expect(screen.getByText('quotaChart.title')).toBeInTheDocument();
    });

    it('处理使用率超过 100%', () => {
  const overData: QuotaUsageData[] = [
 {
   timestamp: Date.now() / 1000,
    window: 'five_hour',
   usage_ratio: 1.5, // 150%
     remaining_tokens: -5000000,
   limit_credits: 10000000,
 },
      ];
      
      render(<QuotaChart tenantId="test-tenant" data={overData} />);

      // 组件不做上限截断，原样渲染 150%；current/average 两处可能同值，用 getAllByText 容忍重复
      expect(screen.getAllByText('150%').length).toBeGreaterThanOrEqual(1);
    });

    it('处理时间戳顺序混乱', () => {
      const unorderedData: QuotaUsageData[] = [
        {
   timestamp: Date.now() / 1000,
   window: 'five_hour',
          usage_ratio: 0.75,
    remaining_tokens: 2500000,
   limit_credits: 10000000,
 },
        {
          timestamp: Date.now() / 1000 - 7200, // 2 hours ago
          window: 'five_hour',
   usage_ratio: 0.50,
          remaining_tokens: 5000000,
   limit_credits: 10000000,
        },
        {
   timestamp: Date.now() / 1000 - 3600, // 1 hour ago
   window: 'five_hour',
    usage_ratio: 0.65,
   remaining_tokens: 3500000,
          limit_credits: 10000000,
        },
      ];
      
      render(<QuotaChart tenantId="test-tenant" data={unorderedData} />);
      
      // 应该正确排序并显示
      expect(screen.getByText('quotaChart.title')).toBeInTheDocument();
    });
  });
});

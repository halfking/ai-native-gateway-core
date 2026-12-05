import React, { useState, useMemo, useCallback, useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import * as ECharts from 'echarts';

/**
 * QuotaChart - 用量图表组件
 * 
 * Week 2 Day 4-5: 显示窗口配额的使用趋势
 * 
 * 功能:
 * - 时间序列图表
 * - 时间范围选择 (24h / 7d / 30d)
 * - 多窗口对比
 * - 实时数据更新
 * - 响应式设计
 */

export type TimeRange = '24h' | '7d' | '30d';
export type WindowKind = 'five_hour' | 'weekly' | 'monthly';

export interface QuotaUsageData {
  timestamp: number;
  window: WindowKind;
  usage_ratio: number;
  remaining_tokens: number;
  limit_credits: number;
}

interface QuotaChartProps {
  tenantId: string;
  data?: QuotaUsageData[];
  windows?: WindowKind[];
  onTimeRangeChange?: (range: TimeRange) => void;
}

/**
 * 获取图表配置
 */
const getChartOption = (data: QuotaUsageData[], windows: WindowKind[], timeRange: TimeRange) => {
  // 按窗口和时间分组数据
  const groupedData: Record<WindowKind, { time: string; ratio: number; remaining: number }[]> = {
    five_hour: [],
    weekly: [],
    monthly: [],
  };

  data.forEach((item) => {
    if (windows.includes(item.window)) {
      const date = new Date(item.timestamp * 1000);
      const timeStr = date.toLocaleTimeString('en-US', {
 hour: '2-digit',
        minute: '2-digit',
        hour12: false,
      });

      groupedData[item.window].push({
        time: timeStr,
 ratio: Math.round(item.usage_ratio * 100),
        remaining: Math.round(item.remaining_tokens / 1000000 * 100) / 100,
      });
    }
  });

  // 获取所有时间点 (用于 X 轴)
  const times = Array.from(
    new Set(
      data
        .filter((d) => windows.includes(d.window))
 .map((d) => {
          const date = new Date(d.timestamp * 1000);
   return date.toLocaleTimeString('en-US', {
     hour: '2-digit',
     minute: '2-digit',
     hour12: false,
          });
        })
    )
  ).sort();

  // 创建 series
  const series = windows.map((window) => ({
    name: window,
    type: 'line',
    data: times.map((time) => {
      const item = groupedData[window].find((d) => d.time === time);
      return item ? item.ratio : null;
    }),
    smooth: true,
    lineStyle: { width: 2 },
    areaStyle: { opacity: 0.2 },
    symbolSize: 4,
  }));

  return {
    color: ['#3b82f6', '#10b981', '#f59e0b'],
    title: {
      text: 'Window Quota Usage Trend',
      left: 'center',
    },
    tooltip: {
      trigger: 'axis',
      formatter: (params: any) => {
 if (!Array.isArray(params)) return '';
 let html = `<div style="padding: 8px;">`;
        params.forEach((p: any) => {
   html += `<div>${p.seriesName}: ${p.value}%</div>`;
        });
        html += `</div>`;
        return html;
      },
    },
    legend: {
      data: windows,
      top: 30,
    },
    grid: {
      left: '10%',
      right: '10%',
      top: '20%',
      bottom: '15%',
      containLabel: true,
    },
    xAxis: {
      type: 'category',
      data: times,
      boundaryGap: false,
    },
    yAxis: {
      type: 'value',
      name: 'Usage %',
      min: 0,
      max: 100,
      axisLabel: {
 formatter: '{value}%',
      },
    },
    series,
  };
};

/**
 * QuotaChart 主组件
 */
export const QuotaChart: React.FC<QuotaChartProps> = ({
  tenantId,
  data = [],
  windows = ['five_hour', 'weekly'],
  onTimeRangeChange,
}) => {
  const { t } = useTranslation();
  const chartRef = React.useRef<HTMLDivElement>(null);
  const chartInstance = React.useRef<any>(null);

  const [timeRange, setTimeRange] = useState<TimeRange>('24h');
  const [selectedWindows, setSelectedWindows] = useState<WindowKind[]>(windows);
  const [loading, setLoading] = useState(false);

  // 获取图表数据 (模拟 API 调用)
  const chartData = useMemo(() => {
    // 过滤数据
    const filtered = data.filter((d) => selectedWindows.includes(d.window));

    if (filtered.length === 0) {
      // 生成模拟数据
      const mockData: QuotaUsageData[] = [];
      const now = Date.now() / 1000;
      selectedWindows.forEach((window) => {
        for (let i = 0; i < 10; i++) {
   mockData.push({
     timestamp: now - i * 3600,
     window,
     usage_ratio: 0.3 + Math.random() * 0.5,
            remaining_tokens: Math.random() * 5000000,
            limit_credits: 10000000,
   });
        }
      });
      return mockData;
    }

    return filtered;
  }, [data, selectedWindows]);

  // 初始化图表
  useEffect(() => {
    if (!chartRef.current) return;

    // 延迟初始化，确保 DOM 已经渲染
    const timer = setTimeout(() => {
      if (!chartInstance.current) {
        chartInstance.current = ECharts.init(chartRef.current);
      }

      const option = getChartOption(chartData, selectedWindows, timeRange);
      chartInstance.current.setOption(option);

      // 响应式调整
      const handleResize = () => {
        chartInstance.current?.resize();
      };
      window.addEventListener('resize', handleResize);

      return () => {
        window.removeEventListener('resize', handleResize);
      };
    }, 100);

    return () => clearTimeout(timer);
  }, [chartData, selectedWindows, timeRange]);

  // 切换时间范围
  const handleTimeRangeChange = useCallback((range: TimeRange) => {
    setTimeRange(range);
    onTimeRangeChange?.(range);
  }, [onTimeRangeChange]);

  // 切换窗口显示
  const handleWindowToggle = useCallback((window: WindowKind) => {
    setSelectedWindows((prev) =>
      prev.includes(window)
        ? prev.filter((w) => w !== window)
 : [...prev, window]
    );
  }, []);

  return (
    <div className="bg-white p-6 rounded-lg shadow-sm space-y-4">
      {/* 标题 */}
      <div className="flex justify-between items-start mb-4">
        <div>
   <h3 className="text-lg font-semibold text-gray-900">
     {t('quotaChart.title')}
          </h3>
   <p className="text-sm text-gray-600 mt-1">
     {t('quotaChart.description')}
   </p>
        </div>
      </div>

      {/* 控制条 */}
      <div className="flex flex-wrap gap-4 items-center justify-between border-b pb-4">
        {/* 时间范围选择 */}
 <div className="flex gap-2">
   {(['24h', '7d', '30d'] as TimeRange[]).map((range) => (
            <button
       key={range}
onClick={() => handleTimeRangeChange(range)}
       className={`px-3 py-2 rounded-md text-sm font-medium transition-colors ${
         timeRange === range
    ? 'bg-blue-600 text-white'
           : 'bg-gray-100 text-gray-700 hover:bg-gray-200'
       }`}
     >
       {t(`quotaChart.range.${range}`)}
     </button>
   ))}
 </div>

        {/* 窗口选择 */}
        <div className="flex gap-2">
          {(['five_hour', 'weekly', 'monthly'] as WindowKind[]).map((window) => (
            <button
       key={window}
       onClick={() => handleWindowToggle(window)}
       className={`px-3 py-2 rounded-md text-sm font-medium transition-colors ${
         selectedWindows.includes(window)
           ? 'bg-blue-100 text-blue-700 border-2 border-blue-600'
    : 'bg-gray-100 text-gray-700 hover:bg-gray-200'
       }`}
            >
       {t(`windowQuota.${window}`)}
     </button>
   ))}
 </div>
      </div>

      {/* 图表容器 */}
      <div className="relative">
        {loading && (
   <div className="absolute inset-0 bg-white bg-opacity-50 flex items-center justify-center rounded-lg z-10">
     <div className="text-gray-600">{t('common.loading')}</div>
   </div>
        )}
 <div
   ref={chartRef}
   className="w-full h-96 rounded-lg"
          style={{ minHeight: '400px' }}
        />
      </div>

      {/* 统计信息 */}
      <div className="grid grid-cols-3 gap-4 pt-4 border-t">
        {selectedWindows.map((window) => {
   const windowData = chartData.filter((d) => d.window === window);
   const latestData = windowData[0];
   const avgRatio =
     windowData.reduce((sum, d) => sum + d.usage_ratio, 0) / windowData.length;

   return (
     <div key={window} className="bg-gray-50 p-4 rounded-lg">
<p className="text-sm font-medium text-gray-700 mb-2">
         {t(`windowQuota.${window}`)}
       </p>
       <div className="space-y-1 text-sm">
         <div className="flex justify-between">
    <span className="text-gray-600">{t('quotaChart.current')}:</span>
    <span className="font-medium">
      {latestData
        ? `${Math.round(latestData.usage_ratio * 100)}%`
        : 'N/A'}
    </span>
  </div>
         <div className="flex justify-between">
    <span className="text-gray-600">{t('quotaChart.average')}:</span>
    <span className="font-medium">
      {`${Math.round(avgRatio * 100)}%`}
    </span>
         </div>
       </div>
     </div>
   );
        })}
      </div>
    </div>
  );
};

export default QuotaChart;

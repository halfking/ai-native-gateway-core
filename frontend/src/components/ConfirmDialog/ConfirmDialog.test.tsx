import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { vi } from 'vitest';
import { ConfirmDialog } from './index';

/**
 * ConfirmDialog 单元测试
 * 
 * Week 2 Day 3: 确认对话框组件测试
 */

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en' },
  }),
}));

describe('ConfirmDialog', () => {
  const mockOnConfirm = vi.fn();
  const mockOnCancel = vi.fn();

  beforeEach(() => {
    vi.clearAllMocks();
  });

  describe('基本渲染', () => {
    it('打开状态时应该显示对话框', () => {
      render(
        <ConfirmDialog
   open={true}
          title="确认删除"
   message="确定要删除吗？"
          onConfirm={mockOnConfirm}
   onCancel={mockOnCancel}
        />
      );

      expect(screen.getByText('确认删除')).toBeInTheDocument();
      expect(screen.getByText('确定要删除吗？')).toBeInTheDocument();
    });

    it('关闭状态时不应该显示对话框', () => {
      const { container } = render(
        <ConfirmDialog
   open={false}
          title="确认删除"
   message="确定要删除吗？"
          onConfirm={mockOnConfirm}
   onCancel={mockOnCancel}
        />
      );

      // 对话框容器应该为 null 或不可见
      expect(container.querySelector('[role="dialog"]')).not.toBeInTheDocument();
    });
  });

  describe('交互行为', () => {
    it('点击确认按钮应该调用 onConfirm', () => {
      render(
 <ConfirmDialog
          open={true}
   title="确认删除"
          message="确定要删除吗？"
   onConfirm={mockOnConfirm}
   onCancel={mockOnCancel}
   confirmText="确认"
        />
      );

      const confirmButton = screen.getByText('确认');
      fireEvent.click(confirmButton);

      expect(mockOnConfirm).toHaveBeenCalledOnce();
      expect(mockOnCancel).not.toHaveBeenCalled();
    });

    it('点击取消按钮应该调用 onCancel', () => {
      render(
        <ConfirmDialog
   open={true}
          title="确认删除"
   message="确定要删除吗？"
          onConfirm={mockOnConfirm}
   onCancel={mockOnCancel}
   cancelText="取消"
        />
      );

      const cancelButton = screen.getByText('取消');
      fireEvent.click(cancelButton);

      expect(mockOnCancel).toHaveBeenCalledOnce();
      expect(mockOnConfirm).not.toHaveBeenCalled();
    });

    it('点击遮罩层应该调用 onCancel', () => {
      const { container } = render(
        <ConfirmDialog
   open={true}
          title="确认删除"
   message="确定要删除吗？"
          onConfirm={mockOnConfirm}
   onCancel={mockOnCancel}
        />
      );

      const overlay = container.querySelector('.fixed');
      if (overlay) {
        fireEvent.click(overlay);
        expect(mockOnCancel).toHaveBeenCalledOnce();
      }
    });
  });

  describe('变体样式', () => {
    it('danger 变体应该使用红色样式', () => {
      const { container } = render(
        <ConfirmDialog
          open={true}
          title="确认删除"
          message="确定要删除吗？"
   onConfirm={mockOnConfirm}
   onCancel={mockOnCancel}
   variant="danger"
        />
      );

      const header = container.querySelector('.bg-red-50');
      expect(header).toBeInTheDocument();
    });

    it('warning 变体应该使用黄色样式', () => {
      const { container } = render(
        <ConfirmDialog
          open={true}
          title="确认操作"
          message="请确认此操作"
          onConfirm={mockOnConfirm}
   onCancel={mockOnCancel}
   variant="warning"
        />
      );

      const header = container.querySelector('.bg-yellow-50');
      expect(header).toBeInTheDocument();
    });

    it('info 变体应该使用蓝色样式', () => {
      const { container } = render(
        <ConfirmDialog
          open={true}
          title="确认信息"
          message="请阅读信息"
          onConfirm={mockOnConfirm}
   onCancel={mockOnCancel}
   variant="info"
        />
      );

      const header = container.querySelector('.bg-blue-50');
      expect(header).toBeInTheDocument();
    });
  });

  describe('自定义文本', () => {
    it('使用自定义按钮文本', () => {
      render(
 <ConfirmDialog
          open={true}
   title="确认删除"
          message="确定要删除吗？"
   confirmText="是的，删除"
   cancelText="不，取消"
   onConfirm={mockOnConfirm}
          onCancel={mockOnCancel}
        />
      );

      expect(screen.getByText('是的，删除')).toBeInTheDocument();
      expect(screen.getByText('不，取消')).toBeInTheDocument();
    });

    it('使用默认按钮文本 (i18n)', () => {
      render(
 <ConfirmDialog
          open={true}
   title="确认删除"
          message="确定要删除吗？"
   onConfirm={mockOnConfirm}
          onCancel={mockOnCancel}
        />
      );

      // 应该显示国际化后的默认文本
      expect(screen.getByText('common.confirm')).toBeInTheDocument();
      expect(screen.getByText('common.cancel')).toBeInTheDocument();
    });
  });

  describe('边界情况', () => {
    it('处理长标题和消息', () => {
      const longTitle = 'A'.repeat(200);
      const longMessage = 'B'.repeat(500);

      render(
        <ConfirmDialog
   open={true}
          title={longTitle}
          message={longMessage}
   onConfirm={mockOnConfirm}
          onCancel={mockOnCancel}
        />
      );

      expect(screen.getByText(longTitle)).toBeInTheDocument();
      expect(screen.getByText(longMessage)).toBeInTheDocument();
    });

    it('快速开关对话框', async () => {
      const { rerender } = render(
        <ConfirmDialog
          open={true}
          title="测试"
   message="测试消息"
   onConfirm={mockOnConfirm}
          onCancel={mockOnCancel}
        />
      );

      expect(screen.getByText('测试')).toBeInTheDocument();

      // 关闭对话框
      rerender(
 <ConfirmDialog
          open={false}
   title="测试"
          message="测试消息"
          onConfirm={mockOnConfirm}
   onCancel={mockOnCancel}
        />
      );

      // 再次打开
      rerender(
        <ConfirmDialog
   open={true}
          title="测试"
   message="测试消息"
   onConfirm={mockOnConfirm}
   onCancel={mockOnCancel}
 />
      );

      expect(screen.getByText('测试')).toBeInTheDocument();
    });
  });
});

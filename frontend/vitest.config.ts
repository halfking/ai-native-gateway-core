import { defineConfig } from 'vitest/config';

// 2026-12-04 L336 轮：frontend/ 测试孤儿治理的最小 runner。
// 判据：只提供执行入口，不改任何组件/测试源码；环境对齐 web/ 的 vitest 5.0.2 + jsdom 24。
// .tsx 转译走 vitest 内置 esbuild（tsconfig jsx=react-jsx 自动运行时），无需 @vitejs/plugin-react。
export default defineConfig({
  test: {
    environment: 'jsdom',
    // 组件测试按 globals 风格书写（只 import { vi }，describe/it/expect 走全局）——
    // 原交付缺 runner，本行为补齐执行面的最小配置；不改任何测试源码。
    globals: true,
    // 测试断言用 toBeInTheDocument 等 jest-dom matcher（原交付缺 runner ⇒ 从未配置）。
    setupFiles: ['@testing-library/jest-dom/vitest'],
    include: ['src/**/*.test.{ts,tsx}'],
  },
});

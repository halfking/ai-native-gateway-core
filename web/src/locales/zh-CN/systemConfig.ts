// systemConfig.ts — 系统配置统一页（/admin/system-config）文案。
// 命名空间：title / desc / tabs / loadFailed。
// ★ 四个 tab：时区 / 环境变量 / 认证体系（统一页原有）＋ 运行时设置
//   （复用旧设置页 SettingsView：11 类配置项、基础设置面板、搜索、详情编辑、回滚）。
export default {
  title: '系统配置',
  desc: '统一管理时区、环境变量、认证体系与运行时设置',
  tabs: {
    timezone: '时区配置',
    env: '环境变量',
    auth: '认证配置',
    runtime: '运行时设置',
  },
  loadFailed: '系统配置数据加载失败，当前仅显示运行时设置。',
}

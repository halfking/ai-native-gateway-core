// systemConfig.ts — 系统配置统一页（/admin/system-config）文案。
// 命名空间：title / desc / tabs / loadFailed / env。
// ★ 四个 tab：时区 / 环境变量 / 认证体系（统一页原有）＋ 运行时设置
//   （复用旧设置页 SettingsView：11 类配置项、基础设置面板、搜索、详情编辑、回滚）。
// ★ env 命名空间（2026-12-05 敏感值治理轮）：环境变量页现在会标出每个值配在
//   哪个环境文件（真实路径 + 行号）、能不能直接改，并允许系统管理员查看明文。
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
  env: {
    title: '环境变量',
    total: '共 {count} 项',
    desc: '这里只读展示部署配置。敏感值已脱敏；系统管理员可以查看明文，并看到每个值具体配在哪个环境文件里。',
    sensitiveGroup: '敏感配置',
    sensitiveBadge: '敏感',
    unset: '未设置',
    reveal: '查看明文',
    hide: '隐藏明文',
    revealing: '正在读取…',
    source: '配置位置',
    sourceUnknown: '本部署未定位到落点',
    ssot: '真源文件',
    managedBy: '托管方',
    directWriteOk: '可直接修改',
    directWriteBlocked: '不可直接修改',
    reason: '不可直接修改的原因',
    remediation: '正确的修正通道',
    effectiveAfter: '生效时机',
    effectiveRestart: '重启服务后生效',
    effectiveDeploy: '重新部署后生效',
    newValue: '新值',
    newValuePlaceholder: '请输入该环境变量的新值',
    writeTargets: '将要写入的文件',
    writeNotice: '写的是环境文件里的原值（写前自动备份）。当前进程仍持有旧值，需要重启服务才会加载。',
    actionUpdated: '改写已有行',
    actionAppended: '追加新行',
    preview: '预览',
    previewing: '正在预览…',
    applying: '正在写入…',
    applied: '已写入 {where}，{effective}。',
    valueRequired: '请先填写新值',
    footer: '环境变量由部署流程提供，修改后需要重启服务才生效，且下次部署可能覆盖它。',
    categories: {
      database: '数据库',
      redis: 'Redis 缓存',
      storage: '存储',
      server: '服务器',
      auth: '认证体系',
    },
  },
  billingWindowQuota: {
  },
}

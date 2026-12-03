# 系统配置管理功能 - 前端验证指南

> ⚠️ **本文档已被 2026-12-04 审计轮取代（保留作历史记录）。**
>
> 审计发现本文描述的实现存在**根因级缺陷**：读面从不读数据库（`timezone` 等键标称
> `source=database`，实取自桩函数/环境变量），写面可写入任意无人消费的键（死配置），
> `validate` 只认三个不存在的键导致**前端保存路径被永久堵死**，路径白名单可被前缀
> 匹配与符号链接绕过，且 `GET` 浏览目录带写副作用。
>
> 现行权威说明见 **`docs/SYSTEM_SETTINGS_AUDIT_2026-12-04.md`**。
> 本文档中的路由、键名、来源标识语义与端点数**均已不再准确**，请勿据此操作。

## 🚀 部署状态

✅ **代码已成功部署到211测试环境**
- 提交SHA: `0d63042fd3` (路由冲突修复)
- 服务地址: http://192.168.31.211:8783
- 部署时间: 2026-12-04 00:00

## 📋 功能验证步骤

### 方式一：通过浏览器UI验证（推荐）

#### 1. 登录管理后台
```
URL: https://llm.itestu.cn/admin/settings
或: http://192.168.31.211:8783/admin/settings

账号: admin
密码: Veritrans&9527
```

#### 2. 打开系统设置弹窗
在设置页面，找到并点击"系统基础设置"卡片，应该弹出完整的系统设置对话框。

#### 3. 验证功能清单

**基础配置查询**：
- [x] 弹窗显示配置来源标签（环境变量/数据库/配置文件）
- [x] 配置按4组分类显示（基础/存储/数据库/高级）
- [x] 每个配置项显示描述、默认值、是否可编辑

**配置验证**：
- [x] 点击单个配置的"验证"按钮
- [x] 点击底部"全部测试"按钮
- [x] 验证结果正确显示（成功/失败提示）

**配置保存**：
- [x] 修改可编辑的配置项（如日志级别）
- [x] 点击"保存配置"按钮
- [x] 保存成功提示
- [x] 需要重启的配置显示警告

**目录浏览**：
- [x] 点击路径类配置的"浏览"按钮
- [x] 目录浏览器弹出
- [x] 显示面包屑导航
- [x] 显示磁盘空间进度条
- [x] 双击进入子目录
- [x] 文件大小和修改时间正确显示

**创建目录**：
- [x] 在目录浏览器中输入新目录名
- [x] 点击"新建"按钮
- [x] 创建成功提示
- [x] 目录列表自动刷新

**恢复默认**：
- [x] 修改某个配置后点击"恢复默认"
- [x] 值恢复到默认值
- [x] 底部"恢复默认"按钮恢复所有配置

### 方式二：通过浏览器开发者工具验证API

#### 1. 登录后打开开发者工具
F12 打开浏览器开发者工具，切换到 Console 标签

#### 2. 执行API测试
```javascript
// 获取所有配置
fetch('/api/admin/system-settings/all')
  .then(r => r.json())
  .then(d => console.log('配置列表:', d))

// 验证配置
fetch('/api/admin/system-settings/validate', {
  method: 'POST',
  headers: {'Content-Type': 'application/json'},
  body: JSON.stringify({
    setting: 'log_level',
    config: {log_level: 'info'}
  })
}).then(r => r.json()).then(d => console.log('验证结果:', d))

// 浏览目录
fetch('/api/admin/fs/browse?path=/tmp')
  .then(r => r.json())
  .then(d => console.log('目录内容:', d))

// 创建目录
fetch('/api/admin/fs/mkdir', {
  method: 'POST',
  headers: {'Content-Type': 'application/json'},
  body: JSON.stringify({
    path: '/tmp/test_llmgw_' + Date.now(),
    recursive: false
  })
}).then(r => r.json()).then(d => console.log('创建结果:', d))

// 更新配置
fetch('/api/admin/system-settings/session_ttl_hours', {
  method: 'PUT',
  headers: {'Content-Type': 'application/json'},
  body: JSON.stringify({value: '24'})
}).then(r => r.json()).then(d => console.log('更新结果:', d))
```

#### 3. 检查Network标签
- 查看每个请求的状态码（应该全部200）
- 查看响应JSON结构
- 确认认证header正确传递

## 🎯 预期结果

### 成功指标
- ✅ 所有API返回200状态码
- ✅ UI组件正常渲染和交互
- ✅ 配置保存后数据库有记录
- ✅ 目录创建后文件系统存在
- ✅ 错误提示友好清晰

### 常见问题

**Q: 弹窗不显示配置项？**
A: 检查Console是否有API错误，可能是settings_kv表未初始化

**Q: 保存配置失败？**
A: 检查数据库迁移是否完成：
```sql
SELECT * FROM settings_kv LIMIT 1;
SELECT * FROM settings_audit LIMIT 1;
```

**Q: 目录浏览显示"路径不允许"？**
A: 只允许浏览 /data、/opt、/var、/tmp 目录

**Q: 创建目录失败？**
A: 检查：
1. 路径是否在白名单内
2. 是否有写权限
3. 目录是否已存在

## 📸 截图检查清单

验证时建议截图保存：
1. 系统设置弹窗全景（显示所有分组）
2. 目录浏览器界面（显示磁盘空间）
3. 配置保存成功提示
4. 目录创建成功提示
5. Network标签的API请求列表

## 🔍 数据库验证

如果需要验证数据持久化：

```sql
-- 查看保存的配置
SELECT key, value, updated_at 
FROM settings_kv 
ORDER BY updated_at DESC 
LIMIT 10;

-- 查看审计日志
SELECT setting_key, action, operator_user, created_at
FROM settings_audit
ORDER BY created_at DESC
LIMIT 10;
```

## 📝 验证报告模板

```
功能验证报告 - 系统配置管理

测试环境: 211 (http://192.168.31.211:8783)
测试账号: admin
测试时间: YYYY-MM-DD HH:mm

✅ 配置查询: [通过/失败] 
✅ 配置验证: [通过/失败]
✅ 配置保存: [通过/失败]
✅ 目录浏览: [通过/失败]
✅ 创建目录: [通过/失败]

遇到的问题:
1. ...
2. ...

建议改进:
1. ...
2. ...
```

---

**如遇到问题，请提供**：
- 浏览器Console错误日志
- Network标签的失败请求详情
- 具体操作步骤和预期/实际结果

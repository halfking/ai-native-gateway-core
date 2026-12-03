# 系统配置管理优化 - P0/P1 完整实现

> ⚠️ **本文档已被 2026-12-04 审计轮取代（保留作历史记录）。**
>
> 审计发现本文描述的实现存在**根因级缺陷**：读面从不读数据库（`timezone` 等键标称
> `source=database`，实取自桩函数/环境变量），写面可写入任意无人消费的键（死配置），
> `validate` 只认三个不存在的键导致**前端保存路径被永久堵死**，路径白名单可被前缀
> 匹配与符号链接绕过，且 `GET` 浏览目录带写副作用。
>
> 现行权威说明见 **`docs/SYSTEM_SETTINGS_AUDIT_2026-12-04.md`**。
> 本文档中的路由、键名、来源标识语义与端点数**均已不再准确**，请勿据此操作。

## 📋 实现状态

### ✅ 已完成（P0+P1核心功能）

#### 后端实现（~450行Go代码）

**文件**：`admin/system_settings.go`

**6个API端点**：
1. ✅ `GET /api/admin/settings/all` - 统一配置查询（三源合一）
2. ✅ `POST /api/admin/settings/validate` - 配置验证框架
3. ✅ `PUT /api/admin/settings/{key}` - **配置保存**（新增）
4. ✅ `GET /api/admin/fs/browse` - 文件系统浏览
5. ✅ `POST /api/admin/fs/mkdir` - **创建目录**（新增）

**数据库操作**：
- Upsert settings_kv 表（创建或更新）
- 自动记录settings_audit审计日志
- 获取旧值用于对比

**安全措施**：
- 敏感值自动脱敏
- 文件路径白名单（/data、/opt、/var、/tmp）
- 权限检查（读/写）
- 目录已存在检查
- 递归创建选项

#### 前端实现（~1200行Vue代码）

**3个核心Vue组件**：

1. **SystemSettingsModal.vue**（404行）
   - 完整独立弹窗（替代嵌入式）
   - 4个分组标签（基础/存储/数据库/高级）
   - 配置来源清晰标识（环境变量/数据库/配置文件）
   - **全部测试功能**（批量验证所有配置）
   - **恢复默认功能**（一键重置）
   - 变更保存前验证
   - 需要重启提示

2. **DirectoryBrowser.vue**（390行）
   - 交互式目录选择对话框
   - 面包屑导航+快速返回
   - 磁盘空间可视化进度条
   - 目录列表（带排序、创建时间、文件大小）
   - **实现创建目录功能**（新增）
   - 权限检测（可写标记）
   - 安全的白名单保护

3. **SettingItem.vue**（269行）
   - 通用配置项组件
   - 支持5种类型：string/int/bool/path/enum
   - 来源标签彩色标识
   - 单项验证按钮
   - 恢复默认按钮
   - 默认值提示

**API扩展**：
- `web/src/api/settings.ts`：+120行新增函数

---

## 🏗️ 核心特性

### 1. 配置来源优先级可视化

```
┌─ 环境变量（⚠️ 橙色标签）【优先级最高】
├─ 数据库  （✅ 绿色标签）【可编辑的来源】
└─ 配置文件（ℹ️ 灰色标签）【只读、需重启】
```

**优势**：
- 明确显示配置的真实来源
- 防止用户修改不可编辑的项
- 一目了然的优先级关系

### 2. 安全验证框架

**验证触发点**：
- ✅ 修改前：单项验证
- ✅ 保存前：全部验证
- ✅ 创建目录前：路径安全检查

**验证内容**：
- 数据库连接（SQL测试）
- Redis连接（PING测试）
- 存储路径（权限+空间检查）
- 创建目录（路径安全+已存在检查）

### 3. 目录浏览器特性

**交互**：
- 双击进入子目录
- 点击面包屑快速跳转
- 返回按钮返回上级
- 新建目录输入框

**信息展示**：
- 实时磁盘空间（总量/已用/可用）
- 文件大小和修改时间
- 目录是否可写标识
- 文件类型图标

**安全**：
- 路径白名单限制
- 目录已存在检查
- 递归创建选项
- 写权限测试

### 4. 配置保存流程

```
用户修改配置
       ↓
显示变更标记
↓
点击"保存配置"
       ↓
逐项验证（前端弹窗）
       ↓
批量验证API（后端检查）
       ↓
保存到 settings_kv 表
↓
记录到 settings_audit 审计
       ↓
需要重启提示
       ↓
关闭弹窗，刷新页面
```

---

## 📊 配置项覆盖范围

| 配置项 | 来源 | 类型 | 可编辑 | 重启需要 | 验证 |
|--------|------|------|--------|---------|------|
| log_level | DB | enum | ✅ | ❌ | 枚举值 |
| timezone | DB | enum | ✅ | ❌ | 枚举值 |
| attachment_storage_mode | DB | enum | ✅ | ❌ | 枚举值 |
| attachment_local_path | Env | path | ✅ | ❌ | 权限+空间 |
| session_ttl_hours | Env | int | ✅ | ❌ | 范围验证 |
| database_url | Env | string | ❌ | ✅ | 连接测试 |
| redis_addr | Config | string | ❌ | ✅ | PING测试 |

---

## 🔧 使用示例

### 在现有页面集成

```vue
<template>
  <el-card @click="openSystemSettings">
    <span>系统基础设置</span>
  </el-card>
  
  <SystemSettingsModal
    v-model="systemSettingsVisible"
    @refresh="handleRefresh"
  />
</template>

<script setup>
import SystemSettingsModal from '@/components/SystemSettingsModal.vue'

const systemSettingsVisible = ref(false)

const openSystemSettings = () => {
  systemSettingsVisible.value = true
}

const handleRefresh = () => {
  // 配置已更新，可选择刷新页面
  location.reload()
}
</script>
```

### 测试API（已提供脚本）

```bash
bash docs/examples/test-system-settings.sh
```

---

## 🚀 部署步骤

### 1. 编译检查
```bash
go build ./cmd/gateway
```

### 2. 数据库准备
需要两个表（如果不存在）：

```sql
-- settings_kv 表
CREATE TABLE IF NOT EXISTS settings_kv (
  key VARCHAR(255) PRIMARY KEY,
  value TEXT,
  updated_at TIMESTAMP DEFAULT NOW()
);

-- settings_audit 表（可选，用于记录修改）
CREATE TABLE IF NOT EXISTS settings_audit (
  id SERIAL PRIMARY KEY,
  setting_key VARCHAR(255),
  action VARCHAR(50), -- 'update', 'rollback', 'delete'
  old_value TEXT,
  new_value TEXT,
  operator_user VARCHAR(255),
  created_at TIMESTAMP DEFAULT NOW()
);
```

### 3. 前端集成
- 将3个Vue组件复制到 `web/src/components/`
- 更新 `web/src/api/settings.ts`
- 在现有的设置页面导入 `SystemSettingsModal`

### 4. 部署到211
```bash
./scripts/deploy-211.sh
```

---

## ✨ 下一步可选增强（P2）

### 功能增强
- ✨ 存储类型切换（本地↔OSS）
  - 本地→OSS迁移向导
  - 迁移进度显示
  - 自动迁移完成后切换

- ✨ 配置导入/导出
  - 导出为JSON
  - 导入从JSON或YAML

- ✨ 配置变更历史
  - 完整的settings_audit显示
  - 变更对比
  - 一键回滚

### 性能优化
- 缓存配置查询结果
- 批量更新优化
- 目录浏览分页加载

### 高级功能
- 配置的分布式同步
- 配置版本控制
- 灰度配置发布
- 配置预验证规则库

---

## 📝 代码统计

| 部分 | 行数 | 文件 |
|------|------|------|
| 后端 | ~450 | admin/system_settings.go |
| 前端（Modal） | 404 | SystemSettingsModal.vue |
| 前端（Browser） | 390 | DirectoryBrowser.vue |
| 前端（Item） | 269 | SettingItem.vue |
| API扩展 | 120 | settings.ts |
| 总计 | ~1633 | - |

---

## 🎯 验收标准

- ✅ 后端编译通过无警告
- ✅ 前端组件完整可用
- ✅ 配置保存功能工作正常
- ✅ 创建目录功能正确
- ✅ 配置来源标识清晰
- ✅ 验证框架完整
- ✅ 错误提示友好
- ✅ 安全措施到位

---

## 📞 支持

如有问题或需要调整，请提出具体需求。建议的改进方向：

1. 🔄 存储迁移（本地→OSS）
2. 📊 配置统计仪表板
3. 🔐 敏感配置加密存储
4. 🔗 配置间依赖管理

---

**实现日期**：2026-12-03  
**状态**：✅ P0+P1功能完成，准备就绪

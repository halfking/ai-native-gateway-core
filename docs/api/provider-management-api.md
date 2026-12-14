# Provider Management API

> ★ **本文档按实现实测重写（2026-12-14）**。
> 原文按“推测的契约”写，与实现有 3 处不符，已订正：
> ① 创建返回 **200 + `{id, message}`**（原文写 201 + 完整对象）；
> ② 更新端点是 **PATCH**（原文写 PUT）；
> ③ 列表返回**裸数组**（原文写 `{providers:[...]}` 包装）。
>
> 实现位置：`admin/providers.go`（路由注册见 `admin/handler.go`）。

## 基础路径

```
/api/providers
```

## 鉴权

- 列表／创建／更新／删除／探测类：全部走 `providerConsole` 包装；其中写操作由 `providerTenantAdminAllowed` 限定为 super_admin（tenant_admin 只读，凭据轮换除外）

## 端点

### 1. 创建供应商

**端点**：`POST /api/providers`

**请求体**：

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `code` | string | 自定义供应商必填 | 唯一供应商编码（catalog 供应商可省略） |
| `display_name` | string | 否 | 显示名 |
| `base_url` | string | 否 | 上游地址（自定义供应商必填） |
| `protocol` | string | 否 | 协议标识 |

**成功响应**：

```
HTTP/1.1 200 OK
Content-Type: application/json

{
  "id": 1,
  "message": "ok"
}
```

**错误响应**：

| 状态码 | 场景 |
|---|---|
| `400` | 请求体非法 / `code` 缺失 / 未知 catalog code / 上游地址非法 |
| `409` | `code` 已存在（`provider already exists: <code>`） |
| `503` | 数据库未配置（`database not configured`） |

> ★ 注意：创建**不返回供应商完整对象**，只返回 `id`。
> 需要详情请再 `GET /api/providers/{id}`。

### 2. 列出供应商

**端点**：`GET /api/providers`

**查询参数**：`search`（按 display_name 模糊匹配）、`health_status`（`healthy`/`warning`/`unreachable`/`unknown`）。

**成功响应**：**裸数组**（不是 `{providers:[...]}` 包装）

```json
[
  {
    "id": 1,
    "code": "openai",
    "display_name": "OpenAI",
    "base_url": "https://api.openai.com/v1",
    "protocol": "openai",
    "enabled": true,
    "routable_binding_count": 3,
    "total_binding_count": 5
  }
]
```

**错误响应**：`503`（数据库未配置）。

### 3. 获取单个供应商

**端点**：`GET /api/providers/{id}`

**路径参数**：`id` — 整数供应商 ID；非整数 → `400`；不存在 → `404`。

### 4. 更新供应商

**端点**：**`PATCH /api/providers/{id}`**

> ★ **不是 PUT** —— 实现（`admin/providers.go#handleProviders`）的 `default:` 分支只接受
> `PATCH`；发 `PUT` 会得到 `405 method not allowed`。

### 5. 软删除供应商

**端点**：`DELETE /api/providers/{id}`

供应商软删除：级联把该供应商下未删除的凭据置为 `deleted` 终态；
**行保留在表里供审计 / FK 完整**（见 `admin/providers.go` 2026-08-31 注释）。

### 6. 供应商模型

`GET /api/providers/{id}/models` — 列出该供应商下的模型；
`DELETE /api/providers/{id}/models` — 清空该供应商下的模型。

> ★ `POST /api/providers/{id}/models` 被**显式拒绝**（`405`）：
> 历史上曾把 POST 别名到 GET，导致读路径被记成 POST 写事件。

### 7. 探测类子端点

| 端点 | 方法 | 说明 |
|---|---|---|
| `/api/providers/probe-url` | POST | 探测（尚未创建）的上游地址 |
| `/api/providers/{id}/probe-url` | POST | 探测已存在的供应商上游地址 |
| `/api/providers/{id}/toggle` | PATCH | 启用／停用 |
| `/api/providers/{id}/check` | POST | 连通性检查 |
| `/api/providers/{id}/diagnose` | POST | 启动诊断 |
| `/api/providers/{id}/diagnose` | GET | 读取诊断结果 |

---

**相关测试**：`admin/provider_endpoints_test.go`、`admin/provider_endpoints_family_gate_test.go`、
`admin/api_validation_test.go`（本轮新增的 nil-db 契约测试）。

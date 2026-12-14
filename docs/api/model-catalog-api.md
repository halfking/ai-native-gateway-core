# Model Catalog API

> ★ **本文档按实现实测重写（2026-12-14）**。
> 原文按“推测的契约”写，与实现有 3 处不符，已订正：
> ① 列表响应是 **`{total, items}`**（原文写 `{models, total, limit, offset}`）；
> ② 过滤参数只有 **`status` / `family` / `modality`** 三个
>    （原文写的 `vendor` / `search` / `limit` / `offset` **实现里不存在**）；
> ③ 模型对象的字段名以实现为准（`items[]` 元素含 `canonical_name`、
>    `context_window`、`parameters_b`、`input_price_cny` 等，原文只列了 4 个字段）。
>
> 实现位置：`admin/models.go`（路由注册见 `admin/handler.go`）。

## 基础路径

```
/api/models
```

## 鉴权

`admin(...)` 包装；**写操作（`POST /api/models`）额外要求 superadmin**
（`RequireSuperAdminForWrite`），读操作允许 user / tenant_admin。

## 端点

### 1. 列出模型

**端点**：`GET /api/models`

**查询参数**（实现实际支持的**全部**参数）：

| 参数 | 类型 | 说明 |
|---|---|---|
| `status` | string | 按模型状态过滤（`mc.status`） |
| `family` | string | 按模型族过滤（`mc.family`） |
| `modality` | string | 按模态过滤（`mc.modality`） |

> ★ 实现**不支持** `vendor` / `search` / `limit` / `offset` ——
> 传了不会报错，但**不会生效**（会被静默忽略）。
> 厂商信息在响应字段里（`vendor`）而不是查询参数里。

**成功响应**：

```json
{
  "total": 2,
  "items": [
    {
      "id": 1,
      "canonical_name": "gpt-4",
      "display_name": "GPT-4",
      "family": "gpt",
      "modality": "text",
      "context_window": 128000,
      "parameters_b": 1.76,
      "notes": null,
      "status": "active",
      "disabled_reason": null,
      "source": "catalog",
      "tags": ["premium", "latest"],
      "tags_locked": false,
      "tags_updated_at": null,
      "created_at": "2026-12-14T10:00:00Z",
      "updated_at": "2026-12-14T10:00:00Z",
      "input_price_cny": 0.0,
      "output_price_cny": 0.0,
      "released_at": null,
      "strengths": null,
      "version_rank": null,
      "cost_tier": null,
      "standard_iq": null,
      "modality_source": ""
    }
  ]
}
```

**错误响应**：`503`（数据库未配置）。

### 2. 获取单个模型

**端点**：`GET /api/models/{id}`

**路径参数**：`id` — 模型 ID；不存在 → `404`；非数字 → `400`。

### 3. 模型别名映射

| 端点 | 方法 | 说明 |
|---|---|---|
| `/api/models/name-mapping` | GET / POST | 名称映射维护 |
| `/api/models/name-mapping/{id}` | — | 单条映射 |

### 4. 触发模型发现

**端点**：`POST /api/models/discover`

启动一次异步模型发现／同步任务（实现：`admin/models.go#triggerDiscover`）。

**错误响应**：`503`（数据库未配置）。

### 5. 创建模型

**端点**：`POST /api/models`

**请求体**：`canonical_name`（必填）、`display_name`、`modality`、
`input_price_cny`、`output_price_cny`。

**鉴权**：superadmin（写操作）。

---

**相关测试**：`admin/model_catalog_read_gate_test.go`（读放行／写拒绝的权限门）、
`admin/api_validation_test.go`（本轮新增的 nil-db 契约测试）。

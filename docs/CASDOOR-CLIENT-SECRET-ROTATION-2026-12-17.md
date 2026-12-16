# Casdoor client secret 轮换方案（待 owner 拍板执行）

**日期**: 2026-12-17
**背景**: L436 轮审计 `origin/feat/llm-gateway-casdoor-integration` 时发现，该分支把
`llm-gateway-bff` 应用在 `auth.itestu.cn` 上的 **client secret 逐字写进了 3 份文档**
（合计 7 处），且该分支已被合流进 `origin/main`。

**状态**: 仓库侧已完成脱敏（`8c036d3c83`）；**凭据侧尚未轮换** —— 轮换属生产写，需 owner 拍板后执行。

---

## 1. 事实与影响面

### 1.1 泄漏了什么

| 项 | 值 |
|---|---|
| Casdoor 端点 | `https://auth.itestu.cn` |
| 应用（Client ID） | `llm-gateway-bff` |
| Organization | `built-in` |
| Client Secret | 明文曾出现在 3 份文档 7 处（已脱敏） |
| 曾出现的文件 | `docs/CASDOOR-INTEGRATION-PLAN.md`（2 处）、`docs/CASDOOR-INTEGRATION-PROGRESS.md`（1 处）、`docs/DEPLOYMENT-CHECKLIST-211.md`（4 处） |

### 1.2 暴露面

1. **git 历史**：该 secret 存在于 `origin/feat/llm-gateway-casdoor-integration` 的
   `43a4380edc` 与 `82920f3255` 两笔提交里，且已随 `8c036d3c83` 进入 `origin/main`。
   ⇒ 仓库侧脱敏**只防继续扩散，不能撤销已泄漏**。
2. **远端分支仍带明文**：该 feature 分支仍可被任何人 fetch。
3. **访问日志面**：本轮已把 `pkg/casdoor` 客户端的凭据传递从 URL query 改为 HTTP Basic
   （`req.SetBasicAuth`），避免后续 secret 进 nginx / 网关访问日志。**这是修复未来的通道，
   不是清理历史。**

### 1.3 业务影响

- 该 secret 是 **client 凭据**（应用身份），不是用户密码。
- 泄漏后果：任何拿到该 secret 的人可以以 `llm-gateway-bff` 应用身份调用 Casdoor 的
  组织/用户读取类 API（`/api/get-organizations`、`/api/get-users` 等）。
- 若该应用的权限范围仅限 `built-in` 组织，则影响面限于该组织下的用户/组织元数据读取。
- **不可自行判定**：`llm-gateway-bff` 在 Casdoor 后台被授予了哪些权限、是否被别的系统复用，
  必须在轮换前查清（见 §3 第 0 步）。

---

## 2. 为什么必须轮换（而不是只脱敏）

| 处置 | 能解决 | 不能解决 |
|---|---|---|
| 只做仓库脱敏 | 阻止明文继续出现在新文件里 | 历史提交、已克隆的副本、远端 feature 分支里的明文仍在 |
| 改写 git 历史 | 主干历史里的明文消失 | 已 fork / 已克隆 / CI 缓存 / 聊天记录里的副本无法收回；且会破坏并行车道 |
| **轮换 secret** | **旧值立即失效** | 已泄漏的历史副本变成无害的废值 |

⇒ **只有轮换能把「已泄漏」变成「已无害」**。历史清理是可选的加固项，不是收口手段。

---

## 3. 轮换步骤（可回滚、每步留痕）

> 执行前置：owner 拍板 + 确认 §1.3 的权限范围 + 选定窗口。

### 第 0 步 · 只读取证（不改任何状态）

```bash
# ① 查 Casdoor 里 llm-gateway-bff 的应用权限范围
#    管理后台 → Applications → llm-gateway-bff → Permissions / Organizations
# ② 查还有哪些服务在用这个 secret（仓内 env 引用 + 211 现网 env）
grep -rn "CASDOOR_CLIENT_SECRET" --include="*.env*" --include="*.yaml" --include="*.yml" .
ssh 211 'docker exec llm-gateway-211-a printenv | grep -i casdoor'
# ③ 确认 211 现网 provider 选择（决定轮换后是否要重启才生效）
```

> 产出：一份「谁在用、用什么权限、是否需要重启」的清单。清单不落地执行前不进入第 1 步。

### 第 1 步 · 在 Casdoor 后台生成新 secret（**旧值暂不失效**）

1. 管理后台 → Applications → `llm-gateway-bff` → 编辑 → 生成新的 client secret。
2. **先不要**禁用旧 secret —— 双 secret 并存期保证现网不中断（见第 2 步的灰度）。

> 若 Casdoor 不支持双 secret 并存 ⇒ 改为「第 1 步生成、第 2 步换配置、第 3 步立即验证、
> 第 4 步再禁用旧值」，且第 2–3 步必须连续完成、失败即回滚。

### 第 2 步 · 更新 211 现网配置

```bash
# ① 写入 211 的 Casdoor 参数（★ 走仓内标准部署脚本或现网既有 env-file，
#    ★ 不要手工拼 docker run ★）
# ② 更新 plugin_config 表里的 casdoor_config（★ 表优先于 env ★，
#    ★ 见 cmd/gateway/plugin_init.go 的参数加载口径 ★）
#    ★ 用管理面 API 更稳（PUT /api/admin/plugin-config）★
# ③ 重启 211 网网容器使 env 生效（若参数来自 env-file）
```

### 第 3 步 · 验证（★ 只读、不写 ★）

```bash
# ① 探针端点：GET /api/admin/plugin-config/casdoor/test-connection
#    ★ 期望 status=ok（★ 仓内 admin/plugin_config_casdoor_probe.go 三态判定 ★）
# ② 新凭据可用、旧凭据已失效：
curl -u "llm-gateway-bff:${NEW_SECRET}" \
  "https://auth.itestu.cn/api/get-organizations?owner=admin" | jq '.status'
curl -u "llm-gateway-bff:${OLD_SECRET}" \
  "https://auth.itestu.cn/api/get-organizations?owner=admin" | jq '.status'
#    ★ 新值期望 "ok"、★ 旧值期望非 ok（★ 这一步是轮换真正生效的判据 ★）
# ③ 网关登录链路回归：Casdoor 登录 → 回调 → /workspace 200
```

### 第 4 步 · 禁用旧 secret

仅当第 3 步全部通过后执行：在 Casdoor 后台作废旧 secret。

### 第 5 步 · 清理可选加固项

- 删除远端 feature 分支 `origin/feat/llm-gateway-casdoor-integration`（★ 确认无人在用后再删 ★）
- 仓库内不再需要保留任何明文 secret 的副本

> ★ **不做 git 历史改写**：★ 并行车道活跃、★ 改写会破坏他人已在途的工作树与已推送的 sha 引用
> ⇒ ★ 代价由「轮换」承担（★ 旧值已作废 ⇒ ★ 历史里的明文是无害废值 ★）。

---

## 4. 回滚

| 情形 | 回滚动作 |
|---|---|
| 第 2 步后 211 起不来 | 改回旧 env-file 里的 secret（★ 第 1 步没禁用旧值 ⇒ ★ 旧值仍有效 ★）→ 重启 |
| 第 3 步验证失败 | 同上（★ 切回旧 secret ★）→ 定位失败点（★ 优先看探针三态里的 auth_failed vs unreachable ★） |
| 第 4 步后才发现问题 | 用第 1 步保存的旧 secret 无法恢复（旧值已禁用）⇒ **第 4 步是单点** ⇒ ★ 第 3 步必须全绿才允许执行 ★ |

⇒ **可回滚窗口＝第 1 步到第 4 步之间**。第 4 步之后不可回滚。

---

## 5. 验收标准

- [ ] 旧 secret 调用 `/api/get-organizations` 返回非 `ok`
- [ ] 新 secret 调用返回 `ok`
- [ ] 211 的 `test-connection` 探针 `status=ok`
- [ ] Casdoor 登录链路真机回归通过（登录 → 回调 → `/workspace` 200）
- [ ] 仓内 `grep -rn "<旧 secret 片段>"` 零命中
- [ ] `origin/feat/llm-gateway-casdoor-integration` 已处置（删除或标记归档）

---

## 6. 本轮已完成的仓库侧处置（无需再动）

| 处置 | 位置 | 效果 |
|---|---|---|
| 文档明文脱敏 | 3 份文档 7 处 | 新文件不再带明文 |
| `curl` 示例改环境变量注入 | `PROGRESS.md`、`DEPLOYMENT-CHECKLIST-211.md` | secret 不进命令历史 |
| 探测 `curl` 改 Basic 头 | `DEPLOYMENT-CHECKLIST-211.md` | secret 不进 URL |
| 客户端凭据改 HTTP Basic | `pkg/casdoor/client.go` | secret 不进 URL / 访问日志 |
| 回归护栏 | `pkg/casdoor/client_test.go`、`pkg/casdoor/mapper_test.go` | 「secret 不进 URL」被钉死 |

**这些处置防的是「继续泄漏」，不能替代第 3 节的轮换。**

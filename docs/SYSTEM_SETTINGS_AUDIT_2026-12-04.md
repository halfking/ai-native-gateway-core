# 系统配置管理（system-settings）批判式审计与根因修复

- 审计日期：2026-12-04
- 后端提交：`92a7b61e0b`（已推送 `origin/main`）
- 审计范围：`admin/system_settings.go` 及其前端配套、`scripts/deploy-seamless-docker.sh` 验收段、211/154/245 部署前置

---

## 一、结论 / 根因

### 总结论

`admin/system_settings.go` **不是**一个独立功能，而是在仓内**既有规范设置平台**之上叠的一层**假门面**。
既有平台（审计前已存在、且被运行时真正使用）：

| 既有能力 | 位置 |
|---|---|
| 设置注册表（spec + 取值 + **来源**） | `settings.Global`（`Spec` / `AllSpecs` / `EffectiveValue(scope,key,tenant) → (raw, source, err)`） |
| 规范写入（含 `prev_value` 回滚链、session-write 键特判、咨询锁） | `settings.StoreDB.Set` |
| 规范审计 | `settings.WriteAudit` + `authIdentity(r)` |
| 写后热应用副作用 | `applyRuntimeSetting` |
| 系统时区（20 个 IANA 候选 + 校验 + 热重载） | `admin/settings_timezone.go`、`/api/admin/system-timezone` |
| 认证体系（原生 / casdoor，含测试后切换） | `admin/auth_config.go`、`/api/admin/auth-config/*` |
| 环境变量清单 | `admin/env_vars.go` |
| 存储配置（读 `settings_kv`） | `admin/storage_config.go` |
| **已上线的完整设置界面** | `web/src/views/SettingsView.vue`（`/admin/settings`，带 i18n、搜索、分类、只读基础设施区、既有测试） |

### 七条根因（逐条含证据与"还原即红"的门）

| # | 根因 | 证据 | 修复 |
|---|---|---|---|
| 1 | **读面从不读库**（死写的镜像形态） | `timezone` 标称 `source=database`，实取自 `getSystemTimezone()`——一个 `// TODO` 桩，恒返回 `Asia/Shanghai`；`attachment_storage_mode` 标称 database，实取自 env。⇒ `PUT` 写进 `settings_kv` 的值 `GET` 永远看不到；**来源标识是谎报** | 读面改为遍历 `settings.Global.AllSpecs()`（platform 作用域），取值与来源由 `EffectiveValue` 给出（它就是运行时读面）；来源如实映射 `db→database`/`env→env`/`default→config` |
| 2 | **写面造死键 + 绕过运行时副作用** | 直接 `INSERT settings_kv`：任意键可写（`test.key` 这类无人消费的键即由此产生）、不校验 enum/类型（`attachment_storage_mode` 标称枚举却收 `"banana"`）、不调 `applyRuntimeSetting`（`ratelimit`/`dispatch`/附件公开 URL 等键写了不生效） | 未注册键 `400` 拒写（从根上消灭死配置）、`spec.Validate` 校验、走 `store.Set` + `applyRuntimeSetting` + `WriteAudit`；时区键写后 `ResetSystemTimezoneCacheForAdminWrite` |
| 3 | **审计操作人恒为 `(system)`** | 读 `ctx.Value("user")`（字符串键）；仓内中间件用私有键 `authContextKey{}` + `*AuthContext` ⇒ **永远取不到**。另 `client_ip` 裸信 `X-Forwarded-For`（可伪造） | 改用 `authIdentity(r)`（仓内唯一真源） |
| 4 | **validate 把前端保存路径永久堵死** | `validateSetting` 只认 `database`/`redis`/`storage` 三个**不存在的键**，对真实键一律 `valid=false`「Unknown setting」；而前端是「validate 通过才保存」⇒ **界面永远存不下去**（直连 API 却能写，故"接口测试全绿"是假绿） | 按注册表 spec 真实校验（`spec.Validate`） |
| 5 | **路径白名单两类绕过（P0）** | ① `strings.HasPrefix` 无边界 ⇒ `/tmpfoo`、`/varfoo`、`/opt-evil` 全部放行；② 不解析符号链接 ⇒ `/tmp` 是全局可写目录，任何进程可建 `/tmp/evil -> /etc`，管理员浏览即读任意目录 | 解析符号链接后要求「等于 root 或位于 `root/` 之下」；白名单根自身也解析一次（macOS `/tmp`→`/private/tmp`，否则合法路径被误拒）；`mkdir` 走「最深存在祖先」解析，防符号链接父目录逃逸 |
| 6 | **GET 有写副作用** | `isWritable` 在**被浏览目录**真实创建 `.write_test` 再删除 ⇒ 一次"浏览"往生产数据目录写文件；违反 GET 只读语义；`Remove` 失败会留残留；与并发写入构成 TOCTOU | `pathWritable` 零副作用（unix `access(2)` / windows mode 位近似，按 OS 拆两文件） |
| 7 | **脱敏泄漏** | `maskSensitive` 返回 `value[:5]+"***"+value[len-5:]` ⇒ 12 位密钥泄露 10/12 字符 | 只给「已设置 + 长度（长度 < 8 时连长度都不给）」 |

另修：`validate` 的 `400` 不再回显解码器原文（`"invalid JSON: "+err.Error()`）。**守卫门 `TestNoInternalErrorEchoIn500Responses` 只扫 500**，此处属门的盲区（见遗留）。

---

## 二、改动文件与关键行为

### 后端

| 文件 | 关键行为 |
|---|---|
| `admin/system_settings.go`（重写） | 读面走注册表、来源如实；写面拒未注册键 + spec 校验 + 规范 store/审计/副作用；`validate` 按 spec 真校验；路径解析符号链接后边界比对；`browse` 不再有写副作用；`maskSensitive` 不再泄露；`GET /all` 新增 `category`/`env_name`/`unit`/`danger_level` 字段（`danger_level` 由 int 显式映射——`go vet` 曾拦下 `string(DangerLevel)` 的乱码 rune） |
| `admin/system_settings_writable_unix.go`（新增） | `//go:build !windows`，`syscall.Access(path, W_OK)` 零副作用可写性判定 |
| `admin/system_settings_writable_windows.go`（新增） | `//go:build windows`，mode 位近似（Windows 无 `access(2)`；近似仅用于 UI 提示，不参与授权） |
| `admin/system_settings_test.go`（新增 430 行） | 15 条用例；此前该功能**零测试**，正是死写长期未被发现的原因 |

**端点契约（未变，前端/运维可继续使用）**

```
GET  /api/admin/system-settings/all          → {settings:{<key>:{...}}, collected_at}
POST /api/admin/system-settings/validate     → {valid, message}（body: {setting, config}）
PUT  /api/admin/system-settings/{key}        → {success, message, key, value}
GET  /api/admin/fs/browse?path=…             → {current_path, parent_path, items, disk_space, writable}
POST /api/admin/fs/mkdir                     → {success, message, path}
```

写操作（PUT / mkdir）新增 `RequireSuperAdminForWrite` 闸：平台级设置与文件系统操作只允许 `super_admin` / `admin_key`。

### 前端（按确认执行：删除死组件）

| 文件 | 处置 |
|---|---|
| `web/src/components/SystemSettingsModal.vue` | **删除**（全仓无调用方，从未挂载；硬编码中文曾触发 CJK 棘轮门 +6） |
| `web/src/components/SettingItem.vue` | **删除**（仅被上面那个弹窗引用） |
| `web/src/components/DirectoryBrowser.vue` | **删除**（仅被上面那个弹窗引用） |
| `web/src/api/settings.ts` | 删除随之成为孤儿的 5 个函数 + 6 个接口（`getSystemSettings`/`validateSetting`/`updateSystemSetting`/`browseFileSystem`/`createDirectory`；`SystemSetting`/`SystemSettingsResponse`/`ValidationResult`/`FileSystemItem`/`DiskSpaceInfo`/`FileSystemBrowseResponse`）。**保留** `updateSpecSetting` 等 `SettingsView` 在用的部分 |

**为什么不挂载而删除**：`/admin/settings` 已有完整可用的 `SettingsView`（规范 API + i18n + 既有测试）。挂载会形成第二套**无 i18n**的重复设置界面，并需上调 CJK 棘轮基线。删除后 CJK 计数 4460 → **4374**（降 86），棘轮门恢复绿。

### 文档

4 份描述旧（已推翻）行为的文档加"已被本审计轮取代"横幅：
`docs/SYSTEM_SETTINGS_IMPLEMENTATION.md`、`docs/SYSTEM_SETTINGS_VERIFICATION_GUIDE.md`、`docs/SETTINGS_KV_INITIALIZATION.md`、`docs/SETTINGS_KV_COMPLETION_REPORT.md`（后者被 `.gitignore` 的 `*_REPORT.md` 忽略，本就是本地产物，未强加）。

---

## 三、测试命令与结果

```
gofmt -l（4 个后端文件）                     → 净
go vet -mod=vendor ./admin                   → EXIT=0
go build -mod=vendor ./admin                 → EXIT=0
GOOS=windows GOARCH=amd64 go build ./admin    → EXIT=0
go test -mod=vendor ./admin（全量）           → ok 119.294s
go test ./admin（本轮 15 条，-v）             → 全部 PASS
变异自证（6 项，逐条还原修复）                 → 6/6 RED（门有牙）
web: pnpm run typecheck（vue-tsc --noEmit）  → EXIT=0
web: node scripts/i18n-cjk-count.mjs          → 4374（基线 4460，降 86）
web: npx vitest run src/i18n/hardcoded_cjk.baseline.test.ts → 3 passed
web: pnpm run build                           → 见提交记录（构建链含 ui-audit --strict 等闸）
```

### 变异自证（证明新测试"有牙"，不是恒绿）

| 变异 | 还原的修复 | 对应门 | 结果 |
|---|---|---|---|
| M1 | 读面不读库（`EffectiveValue` → 恒 default） | `TestGetAllSettingsReadsDatabaseValue` | RED |
| M2 | validate 退化为"只认未知键" | `TestValidateAcceptsRegisteredKeyAndRejectsBadEnum` | RED |
| M3 | 前缀匹配无边界 | `TestResolveAllowedPathRejectsPrefixBypass` | RED |
| M4 | 不解析符号链接 | `TestResolveAllowedPathRejectsSymlinkEscape` | RED |
| M5 | GET 恢复写副作用 | `TestBrowseDoesNotMutateDirectory` | RED |
| M6 | 脱敏恢复明文片段 | `TestMaskSensitiveNeverLeaksPlaintext` | RED |

★ **M6 首次为假红**（还原后触发 `fmt imported and not used` 编译失败，而非断言触发）——按纪律不算证据，已改用"保持可编译"的语义变异重做，确认为真红。

---

## 四、遗留风险

1. **历史验收 401 根因未定位**（如实登记）。
   本轮查证并**证伪**了两个假设：① 验证码门返回 `400` 而非 `401`；② 部署凭据加载器 `_dd_load_admin_credentials` 是**字面解析**（不 `source`），有契约测试钉住 `fixture&literal`，`&` 不会截断口令——且该凭据**当前对活跃槽返回 `200`**。
   ⇒ 因此**未**重新启用"跳过验收"的逃生舱（上一轮那个改动本就未持久化）。下次部署**带门**跑；若再失败，`scripts/ops/check-reconciliation-v2.py` 已内置可执行的 401 排障指引（查 `users` 表 `updated_at` 判断口令漂移）。

2. **154/245 与 211 是两套部署形态**：
   211 = docker（`deploy-seamless-docker.sh`）；154/245 = **systemd**（`deploy-seamless.sh`），不使用 `DD_*` 变量，`check-reconciliation-v2.py` **不会**对其执行。
   硬前置：必须 `export SSH_KEY_154` / `SSH_KEY_245`（`deploy-seamless.sh:213-220` 否则 `exit 1`）；实测 `~/.ssh/id_ed25519` 对两台均认证成功。
   现状：主机可达（rc=0）、无陈旧锁（本地与远端）、CGO=0 交叉编译可行（本地 Docker daemon 不可用但不构成阻塞）。
   槽位实况与契约标称分叉：154 活跃槽实为 **8782**（契约标称 8781）、245 活跃 8781；两台候选口空闲。

3. **同类缺陷在别处（未改，登记）**：`admin/storage_config.go:554` 的 `isWritableDir` 同样是"创建 `.gw_test_writable` 再删"的 GET 写副作用。

4. **守卫门盲区（owner 裁决）**：`TestNoInternalErrorEchoIn500Responses` 只扫 500，`400` 上回显 `err.Error()` 不被拦。本轮已手工收口 `system_settings.go` 的那一处；**是否扩门判据**属 owner 决策（扩门会影响全包存量调用点）。

5. **CJK 棘轮基线未下调**：计数已降到 4374（基线 4460），但**未**执行 `--update-baseline`——收紧共享棘轮会让其他并行车道在途的中文改动变红，属跨车道影响，不单方施加。可由 owner 决定是否收紧。

6. **fs 浏览/建目录暂无 UI**：后端能力已加固并保留（运维可经 API 使用），但对应的 3 个前端组件已作为死代码删除。若需要界面，应在 `SettingsView` 内以**带 i18n** 的方式新建，而非复活无 i18n 的旧弹窗。

7. **`SettingsView` 的既有小瑕疵（未改）**：int 输入框写死 `:min="0"`（若某键允许负值会被静默钳制）；`displayValue` 用 `|| '(未设置)'`（数值 `0`/空串会误显示"未设置"）。

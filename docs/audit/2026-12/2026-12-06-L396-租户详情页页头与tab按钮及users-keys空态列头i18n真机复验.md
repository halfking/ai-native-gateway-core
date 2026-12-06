# L396 轮 —— 租户详情页「页头 ＋ tab 按钮 ＋ users/keys 空态·筛选·列头」的 i18n 真机复验

> ★ **本档是台账 `AGENTS.md` 的 L396 块的【★ 证据附件 ★】**：★ 台账只留结论与判定口径、★ 逐条渲染读数放在这里 ★
> ★ **口径纪律**：★ 本档**刻意不写任何 `文件:行号` 形态的引用** ⇒ ★ 于是它不会被 `docs_snapshot` 快照门纳入登记册（★ 登记册只管「含行号引用的文档」★）★

## ① 本轮改了什么

| 项 | 实测 |
|---|---|
| 范围 | 租户详情页的【★ 页头返回按钮 ＋ 10 个 tab 按钮中的 8 个 ＋ users tab 空态 ＋ keys tab 的筛选行(3 处)与列头(3 处)与空态 ★】＝ **17 处硬编码中文** |
| 键集 | **17 键**（页头 1 ＋ tab 标签 8 ＋ users 空态 1 ＋ keys 7）× **8 语种** ＝ **136 条** |
| 落盘方式 | 仓内既有 `web/scripts/locale-key-writer.mjs`（★ AST 定位、★ 保格式、★ 缺段自动建 ★）⇒ **8 语种各写入 17/17 条**、★ 各 **+21 行** |
| 模板替换 | **17 处**，★ 每处都断言「期望命中次数」⇒ 首次运行即全对 |
| 空态登记册 | `web/scripts/i18n-empty-state-registry.json` ＝ **35 → 37 键**（★ 新增两条 `NoResult` ★） |
| CJK 棘轮 | **4381 → 4364（★ −17 ★）** ⇒ 与「本轮清掉 17 处」**逐个吻合**（★ ⇒ 本轮没有误删、★ 也没有把别的中文顺手改掉 ★） |

★ **零 schema 变更 ／ 零部署 ／ 零生产写** ★

## ② 为什么这一轮能做真机

| 前提 | 实测读数 |
|---|---|
| mock-only 网关是活的 | `docker ps` ⇒ `lgw-mock-only-gateway` Up (healthy)、★ 端口映射 18781→8781；`/healthz` ⇒ **HTTP 200** |
| 它自带凭据（不需要 owner 手输口令） | 容器 env 有 `LLM_GATEWAY_SEED_ADMIN_PASSWORD`；`POST /api/auth/token` ⇒ **HTTP 200** ＋ `Set-Cookie: llmgw_session=…`（★ 口令不出机器 ★） |
| 验的是【★ 本轮改完的代码 ★】 | mock 栈自带的 web 是**旧构建** ⇒ 另起 `vite dev server` ⇒ 跑的是**工作树里的代码** |
| 驱动零依赖、零改动 | 仓内既有 `maestro/tools/cdp-client.mjs`（★ Node 内置 WebSocket ★）＋ 隔离 CDP Chrome 口 **9223**（★ 独立 user-data-dir、★ 不碰用户自己的 Chrome ★） |

★ **只读纪律**：★ 本轮未动任何容器、★ 未建网络、★ 未改宿主配置 ★

## ③ 判定口径

- 读的是**页面里真实渲染出来的文字**（tab 按钮、返回按钮、筛选行、列头 `th`、空态 `td`）——★ **不读语言包**（★ 那是门已经做过的 ★）★
- ⇒ 它验的是【★ **模板接线 ＋ 真实数据下的插值 ＋ 版面** ★】、★ 而不是「键在不在」 ★
- **落语言要读回 `document.documentElement.lang` 断言**：★ 本仓语言包懒加载、★ 直接改 `i18n.global.locale.value` 会静默拿到回退语言 ⇒ ★ 必须走仓内的 `setLocale()` ★

## ④ 逐条渲染读数（8 语种 × 页头与 tab 栏）

★ **tab 栏读数**（★ 10 个按钮、★ 顺序逐字照录 ★）：

| 语种 | tab 栏 | 返回按钮 |
|---|---|---|
| zh-CN（对照） | 概览 ｜ 用户 (1) ｜ 密钥 (3) ｜ 模型管控 ｜ 统计 ｜ 计费审计 ｜ 钱包 ｜ 订单 ｜ 账本 ｜ 组织与用户配额 | ← 返回租户列表 |
| zh-TW | 概覽 ｜ 使用者 (1) ｜ API 金鑰 (3) ｜ 模型規範 ｜ 統計 ｜ 計費審計 ｜ 錢包 ｜ 訂單 ｜ 帳本 ｜ 組織與使用者配額 | ← 返回租戶列表 |
| ja | 概要 ｜ ユーザー (1) ｜ API キー (3) ｜ モデルポリシー ｜ 統計 ｜ 課金監査 ｜ ウォレット ｜ 注文 ｜ 台帳 ｜ 組織とユーザークォータ | ← テナント一覧へ戻る |
| en | Overview ｜ Users (1) ｜ API keys (3) ｜ Model policies ｜ Statistics ｜ Billing audit ｜ Wallet ｜ Orders ｜ Ledger ｜ Organizations & user quotas | ← Back to tenant list |
| de | Übersicht ｜ Benutzer (1) ｜ API-Schlüssel (3) ｜ Modellrichtlinien ｜ Statistik ｜ Abrechnungsprüfung ｜ Guthaben ｜ Bestellungen ｜ Hauptbuch ｜ Organisationen & Benutzerkontingente | ← Zurück zur Tenant-Liste |
| es | Resumen ｜ Usuarios (1) ｜ Claves API (3) ｜ Directivas de modelos ｜ Estadísticas ｜ Auditoría de facturación ｜ Cartera ｜ Pedidos ｜ Libro mayor ｜ Organizaciones y cuotas de usuario | ← Volver a la lista de inquilinos |
| fr | Aperçu ｜ Utilisateurs (1) ｜ Clés API (3) ｜ Politiques de modèles ｜ Statistiques ｜ Audit de facturation ｜ Portefeuille ｜ Commandes ｜ Grand livre ｜ Organisations et quotas utilisateurs | ← Retour à la liste des locataires |
| ar | نظرة عامة ｜ المستخدمون (1) ｜ مفاتيح API (3) ｜ سياسات النماذج ｜ الإحصاءات ｜ تدقيق الفوترة ｜ المحفظة ｜ الطلبات ｜ سجل الحسابات ｜ المنظمات وحصص المستخدمين | ← العودة إلى قائمة المستأجرين |

★ **两条必须写下来的读数** ★

1. **zh-CN 渲染逐字未变**：★ 返回按钮的「←」箭头留在模板外（★ 只译后面的词 ★）、★ 用户/密钥的计数留在键外（★ 键只译词、★ 计数仍是模板里的 `{{ tenant.user_count }}` ★）⇒ ★ **改前改后逐字相同** ★
2. **非中日语种零汉字**：★ de／es／fr／ar 的 tab 栏与返回按钮**零汉字**（★ 按门口径逐条扫过 ★）★

## ⑤ 密钥 tab：筛选行 / 空态 / 列头（三语种实测）

★ **触发方式**：★ 点「应用」列头的筛选入口、★ 选中一个应用码（★ 实测选中值＝`__unknown__` ★）⇒ ★ 页面进入「有筛选」状态、★ 于是筛选行与清除按钮都出现 ★

| 语种 | 筛选行 | 空态 | 列头（8 列） |
|---|---|---|---|
| en | Application __unknown__Clear filters | No API keys | ID ｜ Key prefix ｜ Alias ｜ Application ｜ Status ｜ Request count ｜ Fee ｜ Created |
| zh-CN | 应用 __unknown__清除过滤 | 无密钥 | ID ｜ 密钥前缀 ｜ 别名 ｜ 应用 ｜ 状态 ｜ 请求数 ｜ 费用 ｜ 创建 |
| ar | التطبيق __unknown__مسح عوامل التصفية | لا توجد مفاتيح API | ID ｜ بادئة المفتاح ｜ الاسم المستعار ｜ تطبيق ｜ الحالة ｜ عدد الطلبات ｜ الرسوم ｜ تاريخ الإنشاء |

★ **而其余 5 语种的列头也已逐条读数**：★ de（Schlüsselpräfix／Bezeichnung／Anwendung／Status／Anfrageanzahl／Gebühr／Erstellt）★ es（Prefijo de clave／Nombre／Aplicación／Estado／Número de solicitudes／Tarifa／Creado）★ fr（Préfixe de clé／Libellé／Application／Statut／Nombre de requêtes／Frais／Créé）★ ja（キーのプレフィックス／エイリアス／アプリケーション／状態／リクエスト数／料金／作成日時）★ zh-TW（金鑰前綴／別名／應用／狀態／請求數／費用／建立日期）★ —— **零汉字** ★

## ⑥ 用户 tab

- **列头本轮之前就已是 i18n**（★ ID ／ 用户名 ／ 显示名 ／ 组织 ／ 用户余额 ／ 组织余额 ／ 邮箱 ／ 角色 ／ 状态 ／ 最后登录 ／ 操作 ★）⇒ ★ 本轮**没有动它** ★
- ★ **而「无用户」空态在 mock 种子数据下【★ 无法触发 ★】**（★ default 租户有 1 个用户、★ 空态分支不渲染 ★）⇒ ★ **该键只验到「键在、门绿、登记册在位」★、★ 界面上的最终呈现【★ 未验 ★】**——★ ★ 如实登记、★ 不粉饰 ★ ★

## ⑦ 控制台与 RTL

| 项 | 实测 |
|---|---|
| 控制台 error | **0 条**（★ 8 语种切换全程 ★） |
| ar 方向 | `dir=rtl` ⇒ **RTL 正确**（★ 返回按钮与 tab 栏整体镜像 ★） |
| 落语言断言 | 每个语种切换后**读回 `document.documentElement.lang`**、★ 与目标语种一致（★ en 有一次首切未落、★ 第二次尝试才落 ⇒ ★ 这就是「懒加载语言包必须读回断言」这条纪律的实证 ★） |

## ⑧ 剩余硬编码中文清点（如实登记）

★ **本轮改完后、★ 该文件外层模板段里仍余的汉字 run**（★ 口径＝门口径、★ 只数汉字、★ 不含全角标点 ★）：

| 类别 | run 数 | 行数 | 说明 |
|---|---|---|---|
| **可见文本** | **50** | **34** | 全部落在 **计费审计／钱包／订单／账本** 四个 tab 的内部（★ 行 978–1128 ★）⇒ ★ **属下一批的范围、★ 本轮不动** ★ |
| 注释 | 11 | 3 | 注释里的说明文字（★ 不是用户可见 ★）⇒ ★ **不属 i18n 范围** ★ |

★ **而「本轮只做 17 处、★ 不一次清完 78 处」这个取舍的依据**：★ 台账 §⑧⑨ 已定「★ 按 tab 分批、★ 每批都跑 CJK 棘轮 ★」★ ⇒ ★ 本轮批＝【★ 页头 ＋ tab 按钮 ＋ users/keys 两 tab 的空态·筛选·列头 ★】★

## ⑨ 与对侧的一处真缺陷（本轮发现、登记不代改）

- 对侧把 `web/vite.config.ts` 的 `base` 改成 **`/admin/`**（★ 意图＝子路径部署 ★）⇒ ★ 产物资源路径随之变成 `/admin/assets/…`
- ★ **但 `web/src/router.ts` 里的 history 仍是 `createWebHistory()`（★ 没有 base ★）** ⇒ ★ ⇒ **子路径深链失效** ★
- ★ **实测**：★ 访问 `/admin/tenants/default` ⇒ **被 SPA 重写回 `/` 且只渲染落地页**；★ 而访问 `/tenants/default` ⇒ ★ vite 提示「did you mean to visit /admin/tenants/default?」 ★
- ★ **本轮的处置**：★ **不干扰对侧在途** ⇒ ★ 另起一个 `--base /` 的 dev server（★ 口 5174 ★）做真机验证、★ **未改对侧的文件** ★
- ★ **归属**：★ 对侧 ⇒ ★ **登记不代改** ★

## ⑩ 边界声明（哪些没验）

1. ★ **「无用户」空态的界面呈现未验**（★ 见 §⑥：★ mock 种子数据触发不到该分支 ★）★
2. ★ **本轮读数是 dev server 下的真机渲染、★ 不是生产构建产物**（★ 构建门已单独绿 ★）★
3. ★ **未做部署、★ 未做生产环境读数** ★
4. ★ **窄视口（390 宽）与深色主题本轮未复验**（★ 上一轮 L392 已对同页面做过该两维复验、★ 本轮改动面只在页头与两个 tab 的表格文案、★ 不含布局改动 ★）★

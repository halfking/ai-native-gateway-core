package main

// Bank 启动装配点登记册（12 小时内修订审计 F5）。
//
// ★ 为什么要有这份登记册 ★
//
//	12 小时窗口内的 8 轮 Bank 收口（L493／L495／L496／L497／L498／L499／
//	L500／L501／L502）都是「**发现一个 → 修一个**」⇒ 而 L493 的提交信息
//	已经宣称做过「其余 Bank 启动装配点审计」⇒ 之后却仍被逐轮发现新的缺口
//	⇒ ⇒ **一次一修**的收口方法**不可证伪、也不可防回归**。
//
//	⇒ 本登记册把「Bank 画像下所有启动期降级点」**显式枚举**出来，
//	  并由 `bank_startup_guard_registry_test.go` 做**双向对拍**：
//	  · 登记册里有的闸，必须在 main.go 里有**调用点**（不许登记了不接）
//	  · main.go 里调用的 Bank 闸，必须在登记册里**有登记**（不许偷偷加闸）
//	  · 闸的**定义**必须存在于 bank_startup_guard.go（不许登记了没实现）
//	  ⇒ ⇒ 任何一侧漂移 ⇒ 门禁变红 ⇒ 回归**当场**被挡住。
//
// ★ 语义约定 ★
//
//	· 闸分两类：
//	  - **startup**：启动期拒启（Bank 画像下装配失败 ⇒ slog.Error + os.Exit(1)）
//	  - **runtime**：运行期 fail-closed（装配值可热改 ⇒ 执法点必须在消费点）
//	· 每条登记都要写清「**缺了会变成什么**」⇒ 这是判据的**唯一事实源**：
//	  下一轮审的时候，**先看这张表**，逐行问「这条现在还成立吗」。
//	· 新增 Bank 降级点时，**先登记、再实现**⇒ 门禁会强制这个顺序。

// bankGuardKind 区分闸的执法点。
const (
	bankGuardKindStartup = "startup" // 启动期拒启
	bankGuardKindRuntime = "runtime" // 运行期 fail-closed
)

// bankStartupGuardEntry 是登记册的一行。
type bankStartupGuardEntry struct {
	// Number 是登记序号（与 bank_startup_guard.go 的口径注释对应）。
	Number string
	// Name 是闸函数名（startup 类）或执法点函数名（runtime 类）。
	Name string
	// Kind 是执法点类别（startup / runtime）。
	Kind string
	// Point 描述被守的装配点。
	Point string
	// Semantics 描述「缺了会变成什么」⇒ 下一轮审时的**逐行判据**。
	Semantics string
}

// bankStartupGuardRegistry 是 Bank 画像下全部启动/运行期降级点的登记册。
//
// ★ 顺序＝登记顺序（不是编号顺序）⇒ 编号由 Q4-b 的既有口径决定。
var bankStartupGuardRegistry = []bankStartupGuardEntry{
	{
		Number:    "T-04①",
		Name:      "bankContentAccessStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "管理面正文访问审计 sink（adminDB）",
		Semantics: "缺 sink ⇒ content_auditor 正文访问审计写不进去 ⇒ 该面恒不可用",
	},
	{
		Number:    "T-06③",
		Name:      "bankPromptInjectionStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "v1 输入侧提示词注入 guard",
		Semantics: "总闸开了却无阻断 ⇒ 请求面静默 fail-open",
	},
	{
		Number:    "T-07④⑤",
		Name:      "bankPluginSignatureStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "plugins 目录扫描 ＋ 签名公钥装配",
		Semantics: "清单发现/验签整体缺席 ⇒ 插件面无签名门禁",
	},
	{
		Number:    "⑥",
		Name:      "bankSmartSaniGuardStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "SmartSaniGuard（输入脱敏 ＋ 还原 ＋ 输出闸）",
		Semantics: "降级/失败 ⇒ 输入明文直出上游 ＋ 原文不可还原",
	},
	{
		Number:    "⑦",
		Name:      "bankOutputComplianceStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "输出合规拦截器 ＋ write-time 脱敏函数",
		Semantics: "checker/脱敏函数缺席 ⇒ 输出不经合规拦截直出客户端",
	},
	{
		Number:    "⑧",
		Name:      "bankOutputComplianceBypassStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "cred-recovery 开关跳过 interceptor 链装配",
		Semantics: "开关打开 ⇒ 响应侧输出合规拦截器整体缺席",
	},
	{
		Number:    "⑨",
		Name:      "bankHardBlockPolicyStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "硬阻断清单 env（LLM_GATEWAY_HARD_BLOCK_RULES）",
		Semantics: "解析失败 ⇒ 运维配置的 output/egress 硬阻断项被静默丢弃",
	},
	{
		Number:    "⑩",
		Name:      "bankV2PromptInjectionDetectorStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "v2 管线提示词注入检测器",
		Semantics: "初始化失败 ⇒ governance_prompt_injection stage 空转",
	},
	{
		Number:    "⑪",
		Name:      "bankSensitiveWordEngineStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "敏感词引擎（configs/sensitive_words.json）",
		Semantics: "引擎为空 ⇒ 管理面与 v2 governance_security 拦不了任何东西",
	},
	{
		Number:    "⑫",
		Name:      "bankSecurityKernelStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "双轨安全内核配置（LLM_GATEWAY_SECURITY_KERNEL_*）",
		Semantics: "解析失败 ⇒ 内核退回 off-mode ⇒ 双轨内核检查整体缺席",
	},
	{
		Number:    "⑬",
		Name:      "bankRawAuditLogStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "原始审计数据落盘（LLM_GATEWAY_RAW_LOG_ENABLED）",
		Semantics: "显式关闭 ⇒ P0 审计原始数据不落盘 ⇒ 审计链缺一环",
	},
	{
		Number:    "⑭",
		Name:      "bankPluginRegistryStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "插件注册表（认证/审批插件面）",
		Semantics: "初始化失败 ⇒ 插件面静默退回 legacy 实现",
	},
	{
		Number:    "⑮",
		Name:      "sessionAuditTimeoutActionFor",
		Kind:      bankGuardKindRuntime,
		Point:     "session audit 超时动作（HotReload 项）",
		Semantics: "auto_approve ⇒ 人没响应系统替他批 ⇒ 绕过人工审批闸",
	},
	{
		Number:    "⑪扩展",
		Name:      "bankSensitiveWordEngineEmptyStartupError",
		Kind:      bankGuardKindStartup,
		Point:     "敏感词引擎词表（有效 JSON 但 LoadedWordCount==0）",
		Semantics: "词表为空 ⇒ 引擎放行所有检查 ⇒ 管理面与 v2 governance_security 静默失效",
	},
}

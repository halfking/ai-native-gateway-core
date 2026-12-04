// batch-delete-dead-keys.d.mts — 死键批量清理脚本的类型声明
//
// ★ 为什么需要它：web/tsconfig.json 的 include 只有 `src/**`，
//   而门测试从 src/ 里 import 了 scripts/ 下的 .mjs ⇒ TS 找不到声明 ⇒ TS7016。
//   这里补上脚本的公开 API 形状（纯类型，不含实现）。
//
// ★ 口径：声明必须与 .mjs 的 export 列表【逐字对齐】⇒ 改 .mjs 的导出时，
//   本文件要同步改，否则门测试的类型引用会指向不存在的导出。

export interface LocaleKeyEntry {
  /** 该键路径在文件中的行号（0 起） */
  line: number
  /** 该键的值是不是对象字面量（有自己的块） */
  isObject: boolean
  /** 该键所在行开始时已打开的花括号层数 */
  depth: number
}

export interface ParsedLocale {
  lines: string[]
  /** 键路径 ⇒ 条目；键路径形如 'button.clear'（顶层键就是 'clear'） */
  entries: Map<string, LocaleKeyEntry>
  /** depths[i] = 第 i 行开始时已打开的花括号数 */
  depths: number[]
}

export interface DeleteKeyPathResult {
  /** 是否产生了改动（false ⇒ 未删，原因见 reason） */
  changed: boolean
  /** 改动后的内容（未改动时等于入参） */
  content: string
  /** 实际被删的键路径集合（越界时可能多于请求 ⇒ 工具会拒绝写盘） */
  removedPaths: string[]
  /** 未改动/被拒的原因（空串 = 正常） */
  reason: string
}

export interface SyntaxCheckResult {
  /** 是否真的做了语法检查（false = 解析器不可用，**不冒充通过也不冒充失败**） */
  checked: boolean
  ok: boolean
  reason?: string
}

/** 解析 locale 文件内容 ⇒ 键路径集合。 */
export function parseLocaleKeyPaths(content: string): ParsedLocale

/**
 * 从 locale 文件内容里删除【且只删除】指定键路径。
 * 嵌套键只在它自己的父对象块内删；同名 leaf 的兄弟路径不动。
 */
export function deleteKeyPathFromContent(content: string, keyPath: string): DeleteKeyPathResult

/** 从单个 locale 文件里删除键（按键路径；父路径限定 + 越界守卫 + 语法自检）。 */
export function deleteKeyFromLocale(
  filePath: string,
  namespace: string,
  key: string,
  apply: boolean,
): boolean

/** 验证死键在源码中确实未被使用（true = 确实没引用）。 */
export function verifyKeyNotInUse(namespace: string, key: string): boolean

/** 用 TypeScript 解析器做语法自检（只解析、不执行）。 */
export function syntaxCheck(filePath: string, content: string): SyntaxCheckResult

/** 一行的花括号净增量（忽略字符串字面量里的括号）。 */
export function braceDelta(line: string): number

/** 枚举真实语种目录（从磁盘枚举，不硬编码）。 */
export function listLocaleDirs(): string[]

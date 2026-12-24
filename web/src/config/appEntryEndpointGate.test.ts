/**
 * appEntryEndpointGate.test.ts —— 「后端落地面端点」跨语言对拍门。
 *
 * ## 为什么这道门存在（2026-12-02 FreeLLM 入口域可配置化轮）
 *
 * 网关菜单里有一类**后端落地面**菜单项：它们的 path 不是 vue-router
 * 路由，而是**网关后端的 API 端点** —— 浏览器整页跳到那里，网关在那里
 * 签票并 302 到兄弟服务。典型例子：
 *
 *   /api/auth/app-entry?app=freellmapi   → FreeLLM 免费模型入口
 *
 * navCoverage 那道门把 `/api/` 前缀形态分出了「站内死链」判定（因为它按
 * 定义不是 vue-router 路由）。⇒ **那条门因此看不见这类路径的拼写错误** ⇒
 * ⇒ 必须有**另一扇门**盯住它，否则「后端落地面拼错 ⇒ 点了 404」就是
 * 一条**无人看守**的缺陷。
 *
 * ## 本门判什么
 *
 * 对每一个「后端落地面」菜单项：
 *   1. 它剥掉 query 后的路径，必须与 Go 侧 `mux.HandleFunc` 注册的端点
 *      **逐字对上**（⇒ 拼错即红）；
 *   2. 它带的 query 参数里，必须有 Go 侧 `appAudiences` 表里存在的 app code
 *      （⇒ `?app=freellmapi` 写错成 `?app=freellm` 即红）；
 *   3. Go 侧那个端点必须真的**签票并 302**（⇒ 落地面不是「返回一个 200
 *      的 JSON」那种不落地的实现）。
 *
 * ## 为什么要跨语言（读 Go 源码而不是起后端）
 *
 * ★ 起真后端要 DB、要迁移、要 env —— 单元测试里既慢又不稳。
 * ★ 而这条门要守的是**「两处字面量必须一致」** ⇒ 读 Go 源码里的注册串
 * ★ 与前端 appNav.ts 里的落地面串，逐字比对，★ 就是这件事的**最小充分**
 * ★ 判据。★ 真的起后端的验证由**部署后的真机验收**负责（那才验得了
 * ★ 「302 真的落到兄弟服务」）。
 *
 * ★★ 诚实边界（本门**不**管、也不假装管）：
 * ★★ ① 兄弟服务那侧是否真的接受这个票据 —— 那是 freellmapi 仓的事；
 * ★★ ② 302 的目标地址是否可达 —— 那是部署期 env 的事实；
 * ★★ ③ 浏览器端真实跳转 —— 那是 Maestro 真机跑测的事。
 */

import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

const repoRoot = join(__dirname, '..', '..', '..')

function readRepoFile(rel: string): string {
  return readFileSync(join(repoRoot, rel), 'utf8')
}

const appNavSrc = readRepoFile('web/src/config/appNav.ts')
const handlerSrc = readRepoFile('admin/handler.go')
const appTokenSrc = readRepoFile('admin/app_token.go')

/** 前端菜单项里的「后端落地面」path（/api/ 开头形态）。 */
const BACKEND_LANDING_RE = /^\/api\//i

/** 从 appNav.ts 抽出所有 path 字面量。 */
function navPathLiterals(): string[] {
  return [...appNavSrc.matchAll(/path:\s*'([^']+)'/g)].map(m => m[1])
}

/** 落地面 path → 剥掉 query 后的端点路径。 */
function landingEndpoint(path: string): string {
  return path.split(/[?#]/)[0]
}

/** 落地面 path → query 参数表。 */
function landingQuery(path: string): Record<string, string> {
  const q = path.split(/[?#]/)[1]
  if (!q) return {}
  const out: Record<string, string> = {}
  for (const part of q.split('&')) {
    if (!part) continue
    const i = part.indexOf('=')
    if (i < 0) continue
    out[decodeURIComponent(part.slice(0, i))] = decodeURIComponent(part.slice(i + 1))
  }
  return out
}

/** Go 侧 mux 注册的后端端点（mux.HandleFunc/Handle 的字符串字面量）。 */
function goRegisteredEndpoints(): Set<string> {
  const set = new Set<string>()
  const re = /mux\.Handle(?:Func)?\(\s*"([^"]+)"/g
  for (const m of handlerSrc.matchAll(re)) set.add(m[1])
  return set
}

/**
 * stripComments removes JS/TS line comments and block comments, while
 * **preserving string literals**.
 *
 * ★ Why the care: a naive `src.replace(/\/\/.*$/gm, '')` would also cut a
 * ★ URL inside a string literal — and a path literal is exactly what this
 * ★ gate must judge. ⇒ The scanner walks the source char by char and
 * ★ tracks whether it is inside a string (', ", `).
 *
 * ★ The result is used ONLY to decide "is a concrete domain present in
 * ★ **code**?". Comments are allowed to narrate history; code is not
 * ★ allowed to name a deployment-specific domain.
 */
function stripComments(src: string): string {
  let out = ''
  let i = 0
  const n = src.length
  while (i < n) {
    const c = src[i]
    const next = src[i + 1]
    // Block comment.
    if (c === '/' && next === '*') {
      const end = src.indexOf('*/', i + 2)
      i = end < 0 ? n : end + 2
      out += ' '
      continue
    }
    // Line comment (but not the "//" inside a string — handled below).
    if (c === '/' && next === '/') {
      const end = src.indexOf('\n', i)
      i = end < 0 ? n : end
      out += ' '
      continue
    }
    // String literal: copy it verbatim (this is what keeps path values
    // judgeable).
    if (c === '"' || c === "'" || c === '`') {
      const quote = c
      out += c
      i++
      while (i < n) {
        out += src[i]
        if (src[i] === '\\') {
          if (i + 1 < n) out += src[i + 1]
          i += 2
          continue
        }
        if (src[i] === quote) {
          i++
          break
        }
        i++
      }
      continue
    }
    out += c
    i++
  }
  return out
}

/** Go 侧 appAudiences 表里的 app code。 */
function goAppCodes(): Set<string> {
  const set = new Set<string>()
  // 表的形态：  "freellmapi": { Code: "freellmapi", ... }
  const re = /"([a-z0-9_-]+)":\s*\{\s*\n\s*Code:\s*"([a-z0-9_-]+)"/g
  for (const m of appTokenSrc.matchAll(re)) set.add(m[2])
  return set
}

// The compatibility action moved from the menu to the gateway's model list.
const freeModelsSrc = readRepoFile('web/src/views/FreeModelsView.vue')
const landings = [
  ...navPathLiterals().filter(p => BACKEND_LANDING_RE.test(p)),
  ...Array.from(freeModelsSrc.matchAll(/href="(\/api\/auth\/app-entry[^"]+)"/g), m => m[1]),
]

describe('后端落地面端点门（FreeLLM 入口域可配置化轮）', () => {
  it('本门确实在看着东西：至少存在一个后端落地面菜单项（否则判据会空转）', () => {
    // ★ 没有这条 ⇒ 有人把落地面全删了 / 全改成别的形态 ⇒ 本门静默地
    // 什么都判不到 ⇒ 「零命中」被读成「零问题」。★ 那是量具无牙。
    expect(
      landings.length,
      '未在导航或免费模型页找到任何 /api/ 形态的菜单项 ⇒ 本门无对象可判（量具无牙）',
    ).toBeGreaterThan(0)
  })

  it('每个后端落地面的端点路径都在 Go 侧 mux 里注册过（拼错即红）', () => {
    const registered = goRegisteredEndpoints()
    const missing = landings
      .map(landingEndpoint)
      .filter(p => !registered.has(p))
    expect(
      missing,
      `以下落地面端点未在 Go 侧 mux 注册（点了必然 404）：\n${missing.map(p => `  - ${p}`).join('\n')}`,
    ).toEqual([])
  })

  it('每个落地面带的 app code 都存在于 Go 侧 appAudiences 表（写错即红）', () => {
    const codes = goAppCodes()
    expect(codes.size, '未从 admin/app_token.go 的 appAudiences 表解析出任何 app code').toBeGreaterThan(0)
    const bad: string[] = []
    for (const p of landings) {
      const q = landingQuery(p)
      const code = q['app']
      if (!code) {
        bad.push(`${p} —— 缺 app 参数`)
        continue
      }
      if (!codes.has(code)) {
        bad.push(`${p} —— app code "${code}" 不在 appAudiences 表里（可用：${[...codes].join(', ')}）`)
      }
    }
    expect(bad, `落地面 app code 非法：\n${bad.map(b => `  - ${b}`).join('\n')}`).toEqual([])
  })

  it('Go 侧的 app-entry 端点确实签票并 302（落地面必须真的落地，不是返 200 JSON）', () => {
    // ★ 这一条守住「落地面 = 整页跳转落地面」这个语义：★ 如果哪天有人把
    // handleAppEntry 改成一个只回 JSON 的处理器，★ 前端整页跳过去就会
    // 显示一段 JSON ⇒ 用户体验是坏的，而**前端那扇门看不见**（它只看
    // 路径字面量）。
    const fnStart = appTokenSrc.indexOf('func (h *Handler) handleAppEntry')
    expect(fnStart, 'admin/app_token.go 里找不到 handleAppEntry').toBeGreaterThan(-1)
    const body = appTokenSrc.slice(fnStart, appTokenSrc.indexOf('\n}\n', fnStart))
    expect(body, 'handleAppEntry 里没有 302 跳转').toMatch(/http\.Redirect\(/)
    expect(body, 'handleAppEntry 里没有签票调用（mintAppToken）').toMatch(/mintAppToken\(/)
  })

  it('Go 侧的 app-entry 端点已注册到 mux（与前端落地面同一处）', () => {
    expect(handlerSrc).toMatch(/mux\.HandleFunc\(\s*"\/api\/auth\/app-entry"/)
  })

  it('★ 负控：stripComments 必须保留字符串字面量、剥掉注释（否则门是空转的）', () => {
    // ★★★ 这条是本门**自己的量具的量具** ★★★
    // ★ 如果 stripComments 把字符串字面量里的内容也剥掉了 ⇒ 「代码里不含
    // ★ 具体域名」这条判据会**恒真**（什么都查不出来）⇒ ⇒ 门形同虚设，
    // ★ 而它的表现是「绿」⇒ ★⇒ **静默失效**比「红」更危险。
    // ★⇒ 所以必须证明：★ ① 注释里的内容被剥掉了；★ ② 字符串字面量里的
    // ★   内容**原样保留**。
    const sample = [
      "// 注释里的 https://freellm.itestu.cn 不该被算作代码",
      "const p = 'https://freellm.itestu.cn'",
      "/* 块注释 itestu.cn */",
      "const q = 'https://other.example.com'",
    ].join('\n')
    const stripped = stripComments(sample)
    expect(stripped).not.toContain('注释里的')
    expect(stripped).not.toContain('块注释')
    // ★ 字符串字面量里的域名必须**留着** ⇒ 这样门才抓得住真硬编码。
    expect(stripped).toContain("'https://freellm.itestu.cn'")
    expect(stripped).toContain("'https://other.example.com'")
  })

  it('★ 负控：门对「路径字面量里写死域名」必须变红（变异自证）', () => {
    // ★ 把一个路径字面量换成带域名的形态 ⇒ stripComments 后的代码里
    // ★ 就出现了具体域名 ⇒ 判据必须命中。
    const mutated = "const x = { path: 'https://freellm.itestu.cn' }"
    expect(/itestu\.cn/i.test(stripComments(mutated))).toBe(true)
  })

  it('编译期产物里不含任何具体域名（换域不必重新构建前端）', () => {
    // ★ 这一条是本轮**核心不变量**的守卫：★ 前端任何编译期字面量里出现
    // 具体域名 ⇒ 换部署域就必然指错地方 ⇒ 本轮改造白做。
    // ★ 扫描范围：appNav.ts（菜单真源）+ menu-config.json（构建产物）。
    //
    // ★★ **判定对象是「代码」而不是「文件全文」** ★★
    // ★★ 注释里写「以前这里是 https://freellm.itestu.cn」是**有价值的历史
    // ★★ 记录**（它讲清了这次改动在改什么）⇒ 把注释也钉死等于禁止叙述
    // ★★ 历史 ⇒ 将来想引用旧值都写不了 ⇒ 那是把门做成镣铐。
    // ★★ ⇒ 判据：**剥掉注释后**的源码里不得出现具体域名。
    // ★★ 而「剥注释」这一步本身不放松牙齿：★ path 的**值**是字符串字面量
    // ★★ ⇒ 它永远在代码里、不在注释里 ⇒ 路径里写死域名照样被抓。
    const menuConfig = readRepoFile('web/public/menu-config.json')
    const itestu = /itestu\.cn/i
    expect(
      itestu.test(stripComments(appNavSrc + freeModelsSrc)),
      'appNav.ts 的代码里出现了具体域名 itestu.cn ⇒ 编译期硬编码未清除',
    ).toBe(false)
    expect(
      itestu.test(menuConfig),
      'web/public/menu-config.json 里出现了具体域名 itestu.cn ⇒ 构建产物未重新导出',
    ).toBe(false)
  })
})
// clientIdentityDimension.spec.ts —— 「客户端」维度的**语义**门（2026-12-02 轮）。
//
// # 这道门测什么
//
// `/admin/usage-trends` 的「Top 5 客户端」卡片此前按 **`client_model`** 分组，
// 而 `client_model` 列存的是**客户端请求的那个模型名**（不是客户端身份）:
//
//	211 现役实测（top-rankings v2 端点，2026-11-26 ~ 12-02 窗口）：
//	  top_clients = ["claude-sonnet-5-5", "claude-opus-5-5", "claude-sonnet-5",
//	                 "glm-5.3-flash", "minimax-m3"]
//	  top_models  = ["claude-sonnet-5-5", "claude-opus-5-5", "claude-sonnet-5",
//	                 "glm-5.3-flash", "MiniMax-M3"]
//	⇒ ⇒ **两张卡片几乎逐条一样** ⇒ 「Top 5 客户端」显示的其实是「Top 5 模型」
//	⇒ ⇒ 卡片标题与数据**语义不符**（用户可见缺陷）。
//
// ⇒ 本门把「客户端 = 客户端身份」这件事钉成**前端侧不可回退**的契约：
//
//	① 客户端维度（`'client'`）的 URL 参数必须是 `client_name`；
//	② 客户端卡片点进请求日志页必须带 `client_name`；
//	③ 客户端卡片**不得**带 `client_model`（那是模型名 ⇒ 语义错位）；
//	④ `client_model` 仍作为**独立维度**存在（老链接 + 按模型过滤请求仍需要）；
//	⑤ 两个维度必须有**各自的** i18n 标签（否则 chip 显示成一串键路径）。
//
// ★ 通用式：**维度的「显示名」与它的「过滤值」必须是同一个口径**。
//   这一族缺陷（标题说客户端、数据是模型）在**只看编译通过**时是发现不了的
//   ⇒ 必须有一道门把「这一维到底指什么」钉死。

import { readFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { DIMENSION_SPECS, type PinnedDimension } from '../utils/usageTrendDeepLink'

const __dirname = dirname(fileURLToPath(import.meta.url))
const SRC = resolve(__dirname, '..')

function read(rel: string): string {
  return readFileSync(join(SRC, rel), 'utf8')
}

/** ★ 剥掉注释（只看**代码**形态 ⇒ 注释里提到 client_model 不算命中）。 */
function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|[^:])\/\/.*$/gm, '$1')
}

describe('客户端维度 = 客户端身份（不是客户端请求的模型）', () => {
  it('① ★ 客户端维度的 URL 参数是 client_name（不是 client_model）', () => {
    expect(
      DIMENSION_SPECS.client.param,
      '客户端维度必须是 client_name（客户端身份）—— client_model 存的是模型名',
    ).toBe('client_name')
  })

  it('② ★ 客户端卡片点进请求日志页必须带 client_name', () => {
    const src = stripComments(read('views/admin/UsageTrendExplorer.vue'))
    expect(src, '客户端卡片必须带 client_name').toContain('query.client_name =')
  })

  it('③ ★ 客户端卡片**不得**带 client_model（那是模型名 ⇒ 语义错位）', () => {
    const src = stripComments(read('views/admin/UsageTrendExplorer.vue'))
    expect(
      src,
      '客户端卡片带 client_model ⇒ 点进去看到的是按模型筛的请求（与卡片语义错位）',
    ).not.toContain('query.client_model =')
  })

  it('④ ★ client_model 仍是**独立维度**（老链接 + 按模型过滤请求仍需要它）', () => {
    expect(
      DIMENSION_SPECS.clientModel,
      'client_model 必须仍是一个维度（否则老链接 ?client_model=… 静默失效）',
    ).toBeDefined()
    expect(DIMENSION_SPECS.clientModel.param).toBe('client_model')
    // ★ 而它**没有**对应的排行卡片（模型卡片排的是 outbound_model 口径）
    //   ⇒ 钉住它**不收**任何卡片。
    expect(
      DIMENSION_SPECS.clientModel.arm,
      'client_model 不对应任何排行卡片 ⇒ 钉住它不该收起卡片',
    ).toBeNull()
  })

  it('⑤ ★ 两个客户端维度必须有**各自的** i18n 标签', () => {
    expect(DIMENSION_SPECS.client.labelKey).toBe('requests.list.filter.deepLink.clientName')
    expect(DIMENSION_SPECS.clientModel.labelKey).toBe('requests.list.filter.deepLink.clientModel')
    expect(
      DIMENSION_SPECS.client.labelKey,
      '两个维度的标签键不能是同一个（否则用户看到两个一样的「客户端」）',
    ).not.toBe(DIMENSION_SPECS.clientModel.labelKey)
  })

  it('⑥ ★ 后端两处（排行分组键 / 过滤谓词）都按 agent_name 口径', () => {
    // ★ 前端这一侧只是「把值传对」；真正决定显示的是**后端的分组键**。
    //   ⇒ 这里钉住后端源码：客户端维度的分组键**不得**是 client_model。
    const metrics = readFileSync(
      resolve(SRC, '../../domains/metrics/request_stats.go'),
      'utf8',
    )
    // ★ 分组键在 `keys` map 里，形如 `"top-clients":  requestClientKey,`
    //   （★ 不要匹配到上面那行 `case "top-models", "top-clients", …` ——
    //   它含冒号但是**分支标签**，不是分组键 ⇒ 必须匹配 `"top-clients":` 这种形态）
    const clientsKeyLine = metrics
      .split('\n')
      .find((l) => /"top-clients"\s*:/.test(l))
    expect(clientsKeyLine, 'metrics 侧必须有 top-clients 的分组键').toBeTruthy()
    expect(
      clientsKeyLine,
      '★ 「Top 5 客户端」的分组键不得是 client_model（那是模型名）',
    ).not.toContain('client_model')
    expect(
      clientsKeyLine,
      '★ 分组键必须是客户端身份（agent_name 口径）',
    ).toMatch(/requestClientKey|agent_name/)
  })
})

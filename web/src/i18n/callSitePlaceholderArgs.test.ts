// callSitePlaceholderArgs.test.ts — 「消息声明的占位符，调用点必须都传」门
//
// ★ 这道门补的是既有三道 i18n 门合起来的**盲区**：
//   既有门管「传了但没人显示」（死参数）/「有的语种显示有的不显示」（跨语种平价）；
//   ⇒ 「消息自己声明了 {x}、而调用点没传 x」**无人管** ⇒
//     运行时 vue-i18n 把占位符替换成**空串** ⇒ 界面上出现「mode ()」这类空括号。
//   ⇒ 2026-12-06（L378 轮 · D2）实测 3 处（windowQuota.error.*）
//     + 7 处（standardModelPricing.* 的手工 `.replace('{n}', …)` 形态）。
//
// ★ 门必须**有牙**：本文件末尾的「变异验证」用一个临时源码目录跑同一份判据，
//   故意造一处「声明了 {name} 却没传」的调用点 ⇒ 判据必须报红；
//   再造一处传全的 ⇒ 判据必须判绿 ⇒ ⇒ 证明这道门不是恒绿门。

import { describe, it, expect } from 'vitest'
import { mkdtempSync, writeFileSync, rmSync, mkdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import {
  measurePlaceholderArgs,
  declaredPlaceholders,
  type PlaceholderArgsReport,
} from './callSitePlaceholderArgs'
import { SRC_DIR } from './localeValueQuality'
import { allLocaleValues } from './localeValueQuality'

describe('i18n 调用点参数齐备性门', () => {
  it('当前树 0 违例：消息声明的占位符，调用点都传了', () => {
    const r: PlaceholderArgsReport = measurePlaceholderArgs(SRC_DIR)
    expect(
      r.violations.map(
        (v) =>
          `${v.file}:${v.line} ${v.key} 缺 {${v.missing.join('},{')}} —— ${v.detail}`,
      ),
      '调用点没有传齐消息声明的占位符（vue-i18n 会渲染成空括号）',
    ).toEqual([])
  })

  it('规模下限断言（防空过：一个调用点都没扫到 ⇒ 门恒绿）', () => {
    const r = measurePlaceholderArgs(SRC_DIR)
    expect(r.scannedCallSites).toBeGreaterThan(1000)
    expect(r.literalSitesWithDeclaredPlaceholders).toBeGreaterThan(100)
    // 豁免项必须**看得见**：动态键 / 非对象第二参数 / spread 都应有非零计数，
    // 否则「没判」就变成了「没看见」。
    expect(r.exempt.dynamicKey).toBeGreaterThan(0)
  })

  it('declaredPlaceholders 取 8 语种并集', () => {
    const tables = [...allLocaleValues().values()]
    // standardModelPricing.editModal.resetConfirm 在 8 语种里都声明了 {name}
    expect([...declaredPlaceholders('standardModelPricing.editModal.resetConfirm', tables)].sort()).toEqual([
      'name',
    ])
    // 不存在的键 ⇒ 空集
    expect(declaredPlaceholders('__no_such_key__', tables).size).toBe(0)
  })

  // ── 变异验证：证明这道门有牙 ──────────────────────────────────────────
  it('变异验证：故意造一处「声明了占位符却没传」的调用点 ⇒ 判据必须报红；传全则判绿', () => {
    const dir = mkdtempSync(join(tmpdir(), 'mcode-placeholder-args-'))
    try {
      mkdirSync(join(dir, 'views'), { recursive: true })
      // ① 坏样例：消息声明 {name}，调用点一个参数都没传
      writeFileSync(
        join(dir, 'views', 'Probe.vue'),
        `<template><div>{{ $t('standardModelPricing.editModal.resetConfirm') }}</div></template>\n`,
        'utf8',
      )
      const bad = measurePlaceholderArgs(dir)
      expect(bad.violations.length).toBe(1)
      expect(bad.violations[0].key).toBe('standardModelPricing.editModal.resetConfirm')
      expect(bad.violations[0].missing).toEqual(['name'])
      expect(bad.violations[0].reason).toBe('no-params-object')

      // ② 好样例：把参数传全 ⇒ 同一份判据必须判绿
      writeFileSync(
        join(dir, 'views', 'Probe.vue'),
        `<template><div>{{ $t('standardModelPricing.editModal.resetConfirm', { name: 'x' }) }}</div></template>\n`,
        'utf8',
      )
      const good = measurePlaceholderArgs(dir)
      expect(good.violations).toEqual([])
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('变异验证：第二参数是对象字面量但少传一个 ⇒ 报「params-object-missing」', () => {
    const dir = mkdtempSync(join(tmpdir(), 'mcode-placeholder-args-'))
    try {
      writeFileSync(
        join(dir, 'Probe.ts'),
        `export const s = t('standardModelPricing.editModal.resetConfirm', { other: 1 })\n`,
        'utf8',
      )
      const r = measurePlaceholderArgs(dir)
      expect(r.violations.length).toBe(1)
      expect(r.violations[0].reason).toBe('params-object-missing')
      expect(r.violations[0].missing).toEqual(['name'])
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('变异验证：spread 形态**不**判红（归未决登记册，不得误伤）', () => {
    const dir = mkdtempSync(join(tmpdir(), 'mcode-placeholder-args-'))
    try {
      writeFileSync(
        join(dir, 'Probe.ts'),
        `export const s = t('standardModelPricing.editModal.resetConfirm', { ...summary })\n`,
        'utf8',
      )
      const r = measurePlaceholderArgs(dir)
      expect(r.violations).toEqual([])
      expect(r.exempt.unresolvedParams).toBeGreaterThan(0)
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})

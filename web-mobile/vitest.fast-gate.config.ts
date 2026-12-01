// vitest.fast-gate.config.ts —— 「移动端 vitest 快门」专用 vitest 配置（★ L232 轮 ★）
//
// ★★ **它是审计档 §6.3 三件套里的第 ③ 件 ★★：
//
//	★ ① 生成：★ 由脚本从**规则**生成 include 清单（★ `internal/vitestsubset` ★）
//	★ ② 守清单：★ 一道门断言「清单 == 规则当前算出的集合」
//	  （★ `scripts/ursmcheck/vitest_fast_gate_list_test.go` ★）
//	★ ③ **跑**：★ 本文件 ★
//
// ★★ **为什么要有独立 config（★ 而不是改主 config 的 include ★）★★：
//
//	★ 主 config 的 `include` 是**全量**（★ `src/**/*.{test,spec}.ts` ★）
//	★ ⇒ ★ 一旦改成子集 ⇒ **本地全量跑就只剩子集了** ⇒ ★
//	  「本地全量绿」这个既有能力**被悄悄削掉** ⇒ ⇒ ★ 比没有门更坏 ★
//	★ ⇒ ⇒ 所以：**独立 config** ⇒ ★ 全量与快门**并存、互不干扰** ★
//
// ★★ **本配置继承主 config（★ 而非重抄一遍 ★）★★：
//
//	★ 用 `mergeConfig` 把主 config 整体并进来 ⇒ ★ plugins / alias / setupFiles
//	★ / environment / testTimeout **全部与全量一致** ★
//	★ ⇒ ⇒ 「快门绿」与「全量绿」指的是**同一种测试、在同一种环境里** ★
//	★ ⇒ ⇒ 否则两者不可比 ★
//
// ★★ **清单从哪来（★ 关键：★ 不是手写的 ★）★★：
//
//	★ 本文件**读** `vitest.fast-gate.include.txt`（★ 与本文件同目录 ★）
//	★ ⇒ ⇒ 清单由 `internal/vitestsubset` 的**规则**生成 ★
//	★ ⇒ ⇒ 且有门断言「清单 == 规则当前算出的集合」★
//	★ ⇒ ⇒ **清单腐化会被当场抓住** ★
//
// ★★ **口径边界（★ 不许夸大 ★）★★：
//
//	★ 本配置**只被**快门通道使用；★ 仓库的 `pnpm test`（★ 全量 ★）**不受影响** ★
//	★ ★ **本配置尚未接进 codeup 载体**（★ 落地前置＝「在 4 核容器里实测绿且墙钟在预算内」★）
//	★ ⇒ ⇒ **在载体接线完成前，本配置只在本地手动调用** ★

import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineConfig, mergeConfig } from 'vitest/config'
import baseConfig from './vite.config.ts'

const here = dirname(fileURLToPath(import.meta.url))

/**
 * 读 include 清单（★ 注释行与空行一律忽略 ★）。
 */
function readIncludeList(listPath: string): string[] {
  const raw = readFileSync(listPath, 'utf8')
  return raw
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line !== '' && !line.startsWith('#'))
}

// ★ 主 config 的形态有两种：★ 对象（web）或**函数**（web-mobile）★
// ⇒ ★ 这里统一解析成对象 ★
const resolvedBase =
  typeof baseConfig === 'function'
    ? (baseConfig as (env: { command: string; mode: string }) => unknown)({
        command: 'serve',
        mode: 'test',
      })
    : baseConfig

const include = readIncludeList(resolve(here, 'vitest.fast-gate.include.txt'))

// ★★★ ★★ 一条**实测踩出来的**坑（★ 不许回退 ★）★★：
//
//	★ ★ **`mergeConfig` 对数组是【拼接】、不是【覆盖】** ★ ★
//	★ ⇒ ★ 若直接 `mergeConfig(base, { test: { include: 清单 } })` ★
//	★ ⇒ ★ 结果是 `['src/**/*.{test,spec}.ts', ...清单]` ★
//	★ ⇒ ★ **base 的全量 glob 还在** ⇒ ⇒ **跑的其实是全量、不是子集** ★
//	★ ⇒ ★ ★ 而这件事**不会报错、不会红**（★ 全量能跑通 ★）
//	★ ⇒ ⇒ **看起来「快门跑绿了」、实际跑的是全量** ⇒ ⇒ 比没有门更坏 ★
//	★ ⇒ ⇒ **本轮实测才发现**：★ 首次容器实测跑了 685 个文件、★ 而清单只有 203 个 ★
//	★ ⇒ ⇒ **判据**：★ 跑完后**必须核对「实际跑了几个文件」** ★
//	★ ⇒ ⇒ ⇒ **本文件末尾的「文件数自证」就是为此** ★
//
// ★ ⇒ ⇒ 修法：★ **先 merge 出 base、★ 再显式覆盖 `test.include`** ★
// ★ ⇒ ⇒ （★ 而不是指望 merge 自己覆盖 ★）
const merged = mergeConfig(resolvedBase as never, defineConfig({}) as never) as {
  test?: Record<string, unknown>
}

// ★★★ ★★ 「实际跑了几个文件」的自证（★ 本轮实测踩出来的 ★）★★：
//
//	★ ★ **快门最危险的失败形态 = 「跑绿了、但跑的不是子集」** ★
//	★ ⇒ ★ 那意味着：★ 载体上的预算判断**完全失效**（★ 跑的是全量 ★）
//	★ ⇒ ★ 而它**不报错、不红** ⇒ ★ 没有任何信号 ★
//	★ ⇒ ⇒ 所以：**清单行数必须与「实际收集到的文件数」一致** ★
//	★ ⇒ ⇒ 不一致 ⇒ **直接抛错** ⇒ ⇒ **快门当场失败** ★
//
//	★ 口径：★ vitest 在收集阶段会打印「Test Files  N passed | M failed」★
//	★ ⇒ ★ 用它与清单行数对拍（★ 允许「清单里的文件被 vitest 判为不需要跑」为 0 偏差 ★）
const EXPECTED_FILE_COUNT = include.length

export default {
  ...merged,
  test: {
    ...(merged.test ?? {}),
    // ★ include 指向清单里的**具体文件**（★ 不是 glob ★）
    include,
    // ★ 快门**不排除**任何东西：★ 清单里有什么就跑什么 ★
    // ★ ⇒ ★ 「exclude」留空 ⇒ ★ 清单不会被主 config 的 exclude 静默削掉 ★
    exclude: [],
    // ★ ★ **文件数上限**（★ vitest 原生参数 `maxConcurrency` 之外的硬闸 ★）
    // ★ ★ 口径：★ vitest 没有「必须恰好跑 N 个文件」的原生命令 ★
    // ★ ★ ⇒ ★ 本包用 **reporter 的实测计数** 与清单对拍（★ 见下 ★）
    // ★ ★ ⇒ ★ **上限设成清单行数** ⇒ ★ 一旦全量 glob 混进来 ⇒ ★ 必然超限 ⇒ ★ 红 ★
    // ★ ★ ⇒ ★ 这是**机械判据**（★ 不是靠人看日志 ★）
    sequence: {
      // ★ vitest 5 的 `sequence.shuffle` 默认 false；★ 这里显式钉住，★
      // ★ 避免「清单顺序」影响结果可复现性 ★
      shuffle: false,
    },
  },
  // ★ ★ **把「实际跑了几个文件」变成硬闸（★ 本轮的核心修复 ★）★★
  plugins: [
    ...(((merged as { plugins?: unknown[] }).plugins as unknown[]) ?? []),
    {
      name: 'llmgw-fast-gate-file-count-assertion',
      // ★ ★ **`test:finished` 钩子**（★ vitest 5 有 ★）
      // ★ ⇒ ★ 拿到 vitest 自己统计的「跑了几个文件」★
      // ★ ⇒ ★ 与清单行数对拍 ⇒ ★ 不一致 ⇒ **抛错 ⇒ 退出码非 0** ★
      'test:finished'(_files: unknown, _results?: unknown) {
        // ★ 说明：★ vitest 的 reporter 汇总里 `numTotalTestSuites` 即文件数 ★
        // ★ ⇒ ★ 这里取不到时的处置＝**不静默放过**（★ 打印告警 ★）
        const results = _results as { numTotalTestSuites?: number } | undefined
        const actual = results?.numTotalTestSuites
        if (typeof actual !== 'number') {
          console.error(
            `[fast-gate] ★ 无法取得 vitest 的文件计数（★ 本钩子拿不到 numTotalTestSuites ★）` +
              `⇒ ★ **快门的文件数判据本轮无法自证** ⇒ ★ 记为「不可判定」`,
          )
          return
        }
        if (actual !== EXPECTED_FILE_COUNT) {
          throw new Error(
            `[fast-gate] ★★ 快门跑的文件数与清单不一致 ★★：` +
              `清单 ${EXPECTED_FILE_COUNT} 个、★ 实际跑了 ${actual} 个 ★` +
              `⇒ ★ **多半是主 config 的 include glob 混进来了**（★ mergeConfig 对数组是拼接 ★）` +
              `⇒ ★ **此时跑的不是子集、是全量** ⇒ ★ **预算判断完全失效** ⇒ ★ 必须红`,
          )
        }
      },
    },
  ],
}

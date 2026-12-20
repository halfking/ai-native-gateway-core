// modelListScope.ts — 「模型清单默认隐藏不常用模型」的纯逻辑。
//
// 常用模型口径与后端 /api/routing/available-models 的 popular 一致：
// featured_models（静态精选）∪ 最近使用 ∪ 近 7 天用量 Top-N。
// 集合取不到（空）时退化为全量显示，绝不把整张表隐藏成空表。

export interface ModelScopeLike {
  canonical_name?: string | null
}

export function buildCommonModelNameSet(
  popular: ReadonlyArray<{ canonical_name?: string | null }> | null | undefined,
): string[] {
  const out = new Set<string>()
  for (const item of popular ?? []) {
    const key = (item?.canonical_name ?? '').trim().toLowerCase()
    if (key) out.add(key)
  }
  return Array.from(out)
}

export function splitModelsByCommonScope<T extends ModelScopeLike>(
  models: ReadonlyArray<T>,
  commonNames: ReadonlyArray<string>,
  showAll: boolean,
): { visible: T[]; commonCount: number; hiddenCount: number; scopeActive: boolean } {
  const commonSet = new Set(commonNames.map((n) => n.trim().toLowerCase()).filter(Boolean))
  if (commonSet.size === 0) {
    return { visible: models.slice(), commonCount: models.length, hiddenCount: 0, scopeActive: false }
  }
  const isCommon = (m: T) => commonSet.has((m.canonical_name ?? '').trim().toLowerCase())
  const commonCount = models.reduce((acc, m) => acc + (isCommon(m) ? 1 : 0), 0)
  if (showAll) {
    return { visible: models.slice(), commonCount, hiddenCount: 0, scopeActive: true }
  }
  const visible = models.filter(isCommon)
  return { visible, commonCount, hiddenCount: models.length - visible.length, scopeActive: true }
}

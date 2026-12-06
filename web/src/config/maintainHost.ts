/**
 * maintainHost — 新 IA 下把 /maintain/* 外链改写为壳内宿主路由。
 *
 * 真源路径仍是 /maintain/...（maintain SPA / menu/ops）；宿主前缀 /maintain-host
 * 只存在于网关 SPA，用于保住 IaPreviewSidebar，避免整页跳到 OpsShell。
 */

export const MAINTAIN_HOST_PREFIX = '/maintain-host'

/** /maintain/ops/overview → /maintain-host/ops/overview；非 /maintain 前缀原样返回。 */
export function toMaintainHostPath(maintainPath: string): string {
  if (!maintainPath.startsWith('/maintain/') && maintainPath !== '/maintain') {
    return maintainPath
  }
  if (maintainPath === '/maintain') return MAINTAIN_HOST_PREFIX
  return MAINTAIN_HOST_PREFIX + maintainPath.slice('/maintain'.length)
}

/** /maintain-host/ops/overview → /maintain/ops/overview；其它原样。 */
export function fromMaintainHostPath(hostPath: string): string {
  if (!hostPath.startsWith(MAINTAIN_HOST_PREFIX)) return hostPath
  if (hostPath === MAINTAIN_HOST_PREFIX) return '/maintain'
  return '/maintain' + hostPath.slice(MAINTAIN_HOST_PREFIX.length)
}

/** 当前路由是否落在 maintain 宿主上。 */
export function isMaintainHostPath(path: string): boolean {
  return path === MAINTAIN_HOST_PREFIX || path.startsWith(MAINTAIN_HOST_PREFIX + '/')
}

/**
 * 新 IA 下：external + /maintain/* → 改写为宿主路径并清 external。
 * 旧 IA / 非 maintain 外链：原样。
 */
export function mapExternalMaintainForNextIa<T extends { path: string; external?: boolean }>(
  resolved: T,
  isNextIa: boolean,
): T {
  if (!isNextIa || !resolved.external) return resolved
  if (!resolved.path.startsWith('/maintain/') && resolved.path !== '/maintain') return resolved
  return {
    ...resolved,
    path: toMaintainHostPath(resolved.path),
    external: false,
  }
}

/**
 * 活性匹配用：把 /maintain-host/... 映回 /maintain/...，使 item.path 仍可用原真源。
 */
export function navActivePath(currentPath: string): string {
  return isMaintainHostPath(currentPath) ? fromMaintainHostPath(currentPath) : currentPath
}

/** 旧升级灰度路径 → 发版中心灰度分区（iframe / 书签兼容）。 */
export function rewriteRetiredMaintainPath(maintainPath: string): string {
  const pathOnly = maintainPath.split('?')[0] || maintainPath
  if (pathOnly === '/maintain/ops/autoupdate') {
    return '/maintain/ops/releases?section=gray'
  }
  return maintainPath
}

/** iframe src：同源 /maintain/<rest>，保留 query（不含网关 ?ia= 干扰时由调用方决定）。 */
export function maintainIframeSrcFromHostPath(hostPath: string, fullPath?: string): string {
  let maintainPath = fromMaintainHostPath(hostPath.split('?')[0] || hostPath)
  maintainPath = rewriteRetiredMaintainPath(maintainPath)
  // 宿主 fullPath 的 query 一般含 ia=next；iframe 内 maintain SPA 不读该键，
  // 传入无害。为减少噪音，剥离 ia。
  // 若已改写为 releases?section=gray，不再叠加旧 query（避免互相覆盖）。
  if (maintainPath.includes('?')) return maintainPath
  if (!fullPath || !fullPath.includes('?')) return maintainPath
  const q = fullPath.indexOf('?')
  const params = new URLSearchParams(fullPath.slice(q + 1))
  params.delete('ia')
  const qs = params.toString()
  return qs ? `${maintainPath}?${qs}` : maintainPath
}

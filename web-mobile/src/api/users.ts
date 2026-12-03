import { req, type RequestOptions } from './client'

/** 用户钱包行（PATCH /api/users/{id}/wallet 响应 & 列表项 wallet 字段）。 */
export interface UserWalletInfo {
  balance_credits: number | null
  credit_limit_credits: number | null
  credit_policy: 'warn' | 'block'
}

export interface ManagedUser {
  id: number
  tenant_id: string
  username: string
  display_name: string
  email: string
  role: string
  enabled: boolean
  must_change_password: boolean
  last_login_at: string | null
  created_at: string
  /** ★ 后端带 omitempty ⇒ 未配置钱包的用户没有该键（不是 null）。 */
  wallet?: UserWalletInfo
}

export function fetchManagedUsers(options?: RequestOptions): Promise<ManagedUser[]> {
  return req<unknown>('GET', '/api/users', undefined, options).then((data) => {
    if (!Array.isArray(data)) throw new Error('users response must be an array')
    return data as ManagedUser[]
  })
}

export function setManagedUserEnabled(id: number, enabled: boolean, options?: RequestOptions): Promise<ManagedUser> {
  return req<ManagedUser>('PUT', `/api/users/${id}`, { enabled }, options)
}

// ── 用户钱包（2026-12-03 三级配额制移动端接线）────────────────────────
// 契约与 admin/users.go updateUserWallet 对齐；测试钉在 usersWallet.test.ts。

/** PATCH 体：三键各自可选，缺省键 = 保持不变；credit_limit_credits: null = 不限。 */
export interface UserWalletPatch {
  balance_credits?: number
  credit_limit_credits?: number | null
  credit_policy?: 'warn' | 'block'
}

/** PATCH /api/users/{id}/wallet ⇒ {wallet: {…}}（指针可 null、policy 带 COALESCE 默认）。 */
export function updateUserWallet(id: number, patch: UserWalletPatch, options?: RequestOptions): Promise<UserWalletInfo> {
  return req('PATCH', `/api/users/${id}/wallet`, patch, options).then((data) => {
    const raw = data as { wallet?: unknown } | undefined
    const w = raw?.wallet
    if (!w || typeof w !== 'object') throw new Error('响应形状不符：缺 wallet 包装键')
    
    const obj = w as Record<string, unknown>
    
    // 归一化：undefined → null（omitempty 形态）
    const balance = obj.balance_credits === undefined ? null : (obj.balance_credits as number | null)
    const limit = obj.credit_limit_credits === undefined ? null : (obj.credit_limit_credits as number | null)
    
    // 收敛：未知 policy → warn（后端 COALESCE + CHECK 双保险的前端镜像）
    let policy: 'warn' | 'block' = 'warn'
    const rawPolicy = obj.credit_policy
    if (rawPolicy === 'warn' || rawPolicy === 'block') {
      policy = rawPolicy
    }
    
    return { balance_credits: balance, credit_limit_credits: limit, credit_policy: policy }
  })
}

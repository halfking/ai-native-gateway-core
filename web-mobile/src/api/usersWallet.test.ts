import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { req } from '@/api/client'
import { updateUserWallet, type UserWalletPatch } from '@/api/users'

/**
 * 用户钱包 API 不变量（2026-12-03，三级配额制移动端接线）。
 *
 * ★ 钉住的后端契约（admin/users.go updateUserWallet）：
 *   ① PATCH /api/users/{id}/wallet —— 只允许 PATCH/PUT（GET ⇒ 405）。
 *   ② 请求体三键各自可选：**缺省键 = 保持不变**（不是清零）。
 *   ③ `credit_limit_credits: null` = 设为不限；数值 = 设值。
 *   ④ 响应恒为 `{wallet: {balance_credits, credit_limit_credits, credit_policy}}`
 *      —— balance/limit 是**指针**（可为 null），policy 带 COALESCE 默认 'warn'。
 *   ⑤ 未知形状必须显式抛错，不能把坏响应静默读成成功。
 */

vi.mock('@/api/client', () => ({
  req: vi.fn(),
}))

const reqMock = req as unknown as ReturnType<typeof vi.fn>

const WALLET_OK = {
  wallet: { balance_credits: 1200, credit_limit_credits: 5000, credit_policy: 'warn' },
}

beforeEach(() => {
  reqMock.mockReset()
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('updateUserWallet', () => {
  it('走 PATCH + /api/users/{id}/wallet 路径，透传 patch 体', async () => {
    reqMock.mockResolvedValue(WALLET_OK)
    const patch: UserWalletPatch = { balance_credits: 1200, credit_limit_credits: 5000, credit_policy: 'warn' }
    const r = await updateUserWallet(7, patch)
    expect(reqMock).toHaveBeenCalledWith('PATCH', '/api/users/7/wallet', patch, undefined)
    expect(r).toEqual({ balance_credits: 1200, credit_limit_credits: 5000, credit_policy: 'warn' })
  })

  it('★ credit_limit_credits: null = 设为不限（不是缺省=保持）', async () => {
    reqMock.mockResolvedValue({ wallet: { balance_credits: 1, credit_limit_credits: null, credit_policy: 'block' } })
    const r = await updateUserWallet(7, { credit_limit_credits: null })
    expect(r.credit_limit_credits).toBeNull()
    expect(r.credit_policy).toBe('block')
  })

  it('★ 响应缺 wallet 包装键 ⇒ 显式抛错（不得静默成功）', async () => {
    reqMock.mockResolvedValue({ balance_credits: 1, credit_policy: 'warn' })
    await expect(updateUserWallet(7, { credit_policy: 'block' })).rejects.toThrow(/响应形状不符/)
  })

  it('★ 响应 wallet 为 null（后端把坏行序列化成 null）⇒ 显式抛错', async () => {
    reqMock.mockResolvedValue({ wallet: null })
    await expect(updateUserWallet(7, {})).rejects.toThrow(/响应形状不符/)
  })

  it('★ credit_policy 未知值收敛为 warn（后端 COALESCE + CHECK 双保险）', async () => {
    reqMock.mockResolvedValue({ wallet: { balance_credits: 0, credit_limit_credits: null, credit_policy: 'weird' } })
    const r = await updateUserWallet(7, { credit_policy: 'warn' })
    expect(r.credit_policy).toBe('warn')
  })

  it('响应 credit_limit_credits 缺键（omitempty 形态）⇒ 归一为 null', async () => {
    reqMock.mockResolvedValue({ wallet: { balance_credits: 3, credit_policy: 'warn' } })
    const r = await updateUserWallet(7, { balance_credits: 3 })
    expect(r.credit_limit_credits).toBeNull()
  })
})

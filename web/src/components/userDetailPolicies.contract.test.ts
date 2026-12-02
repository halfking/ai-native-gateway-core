import { beforeAll, describe, expect, it } from 'vitest'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'

// userDetailPolicies.contract.test.ts — 2026-12-02「org/user 级模型管控接线」
// 的前端契约钉测（沿 userDetailKeys.contract.test.ts 同款源码契约范式）。
//
// 为什么是源码契约而不是渲染测试：抽屉挂 SubjectModelPolicyPanel 需要
// super_admin store 态 + 用户 prop + 三处 tab 状态机联动，渲染测试要构造的
// 前置态太多；而本轮要钉的是「接线写法」本身——改回去就该红。
//
// 被钉住的行为：
//   P1 抽屉必须挂 SubjectModelPolicyPanel（scope='user'）
//   P2 模型管控标签页必须 super_admin 门禁（后端子树是 superAdmin 硬门槛）
//   P3 切用户必须重挂面板（:key="user.id"，防上一个用户的策略残留）
//   P4 8 语种都要有 users.detail.policiesTab 键
//   P5 OrgDetailView 必须挂 scope='org' 的面板
//   P6 api 层必须指向两个既有后端端点（orgs/users model-policies）

async function readRepoFile(...segments: string[]): Promise<string> {
  const candidates = [
    resolve(process.cwd(), ...segments),
    resolve(process.cwd(), 'web', ...segments),
  ]
  for (const path of candidates) {
    try {
      return await readFile(path, 'utf8')
    } catch {
      // 试下一个候选路径（从仓根跑 vs 从 web/ 跑）
    }
  }
  throw new Error(`${segments.join('/')} not found in candidate paths`)
}

const LOCALES = ['zh-CN', 'zh-TW', 'en-US', 'ja-JP', 'de-DE', 'fr-FR', 'es-ES', 'ar-SA']

describe('用户/组织详情 · 模型管控接线契约（2026-12-02）', () => {
  let drawer: string
  let orgDetail: string
  let api: string

  beforeAll(async () => {
    drawer = await readRepoFile('src', 'components', 'UserDetailDrawer.vue')
    orgDetail = await readRepoFile('src', 'views', 'OrgDetailView.vue')
    api = await readRepoFile('src', 'api', 'subject-model-policy.ts')
  })

  it('P1 抽屉挂 SubjectModelPolicyPanel 且 scope="user"', () => {
    expect(drawer).toContain('SubjectModelPolicyPanel')
    expect(drawer).toMatch(/scope="user"/)
  })

  it('P2 模型管控标签页 super_admin 门禁（canManagePolicies）', () => {
    // 后端 /api/admin/users/{id}/model-policies 子树是 superAdmin 硬门槛
    // ⇒ 前端 tab 与面板都必须挂在同一道门后。
    expect(drawer).toContain('canManagePolicies')
    expect(drawer).toMatch(/canManagePolicies[^=]*=[^=]*computed/)
    expect(drawer).toMatch(/canManagePolicies[^\n]*isSuperAdmin\(\)/)
    // tab 按钮与 tab 内容都挂门禁
    expect(drawer).toMatch(/v-if="canManagePolicies"[\s\S]{0,200}@click="switchTab\('policies'\)"/)
    expect(drawer).toMatch(/activeTab === 'policies' && canManagePolicies/)
  })

  it('P3 切用户重挂面板（:key 绑 user.id）', () => {
    expect(drawer).toMatch(/:key="user\.id"/)
  })

  it('P4 8 语种都定义 users.detail.policiesTab', async () => {
    for (const loc of LOCALES) {
      const src = await readRepoFile('src', 'locales', loc, 'users.ts')
      expect(src, `${loc} users.ts missing policiesTab`).toMatch(/policiesTab:/)
    }
  })

  it('P5 OrgDetailView 挂 scope="org" 的面板', () => {
    expect(orgDetail).toContain('SubjectModelPolicyPanel')
    expect(orgDetail).toMatch(/scope="org"/)
    expect(orgDetail).toMatch(/:subject-id="orgId"/)
  })

  it('P6 api 层指向两个既有后端端点', () => {
    expect(api).toContain('/api/admin/orgs/${id}/model-policies')
    expect(api).toContain('/api/admin/users/${id}/model-policies')
    // 五个动作齐全（list/create/patch/delete/undelete）
    expect(api).toMatch(/export function listSubjectModelPolicies/)
    expect(api).toMatch(/export function createSubjectModelPolicy/)
    expect(api).toMatch(/export function patchSubjectModelPolicy/)
    expect(api).toMatch(/export function deleteSubjectModelPolicy/)
    expect(api).toMatch(/export function undeleteSubjectModelPolicy/)
  })

  it('P7 面板组件 8 语种 locale 文件齐全且被 index.ts 引用', async () => {
    for (const loc of LOCALES) {
      const mod = await readRepoFile('src', 'locales', loc, 'subjectModelPolicyPanel.ts')
      expect(mod, `${loc} subjectModelPolicyPanel.ts missing`).toMatch(/export default/)
      const idx = await readRepoFile('src', 'locales', loc, 'index.ts')
      expect(idx, `${loc} index.ts not importing subjectModelPolicyPanel`).toContain("import subjectModelPolicyPanel from './subjectModelPolicyPanel'")
    }
  })
})

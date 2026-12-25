import { req } from './_core'

// subject-model-policy.ts — org/user 级模型策略前端接线（2026-12-02）。
//
// 后端 admin/org_model_policies.go（2026-11-27 三级配额制轮）已有完整 CRUD：
//   GET    /api/admin/orgs/{id}/model-policies            列表（含软删 when include_deleted=true）
//   POST   /api/admin/orgs/{id}/model-policies            创建 {canonical_name, mode, reason}
//   PATCH  /api/admin/orgs/{id}/model-policies/{pid}      改 reason/mode
//   DELETE /api/admin/orgs/{id}/model-policies/{pid}      软删
//   POST   /api/admin/orgs/{id}/model-policies/{pid}/undelete  恢复
// /api/users/{id}/model-policies/* 同形。
//
// 与 tenant 级（tenant-model-policy.ts）的差异：
//   - 行带 mode（deny=黑名单 / allow=白名单），tenant 级恒 deny 语义；
//   - org/user 两表无 RLS ⇒ 无 check/audit 子端点（tenant 级独有）。

export interface SubjectModelPolicy {
  id: number
  subject_id: number
  mode: 'deny' | 'allow' | string
  canonical_name: string
  reason: string
  created_by: string
  deleted_at: string | null
  deleted_by: string | null
  created_at: string
  updated_at: string
}

export interface SubjectModelPolicyListResp {
  policies: SubjectModelPolicy[]
  count: number
}

export type SubjectScope = 'org' | 'user'

function base(scope: SubjectScope, subjectId: number): string {
  const id = encodeURIComponent(String(subjectId))
  return scope === 'org'
    ? `/api/admin/orgs/${id}/model-policies`
    : `/api/users/${id}/model-policies`
}

export function listSubjectModelPolicies(
  scope: SubjectScope, subjectId: number, opts: { includeDeleted?: boolean } = {},
) {
  const qs = opts.includeDeleted ? '?include_deleted=true' : ''
  return req<SubjectModelPolicyListResp>(`GET`, `${base(scope, subjectId)}${qs}`, undefined, { cacheTtlMs: 0 })
}

export function createSubjectModelPolicy(
  scope: SubjectScope, subjectId: number,
  body: { canonical_name: string; mode?: 'deny' | 'allow'; reason?: string },
) {
  return req<{ id: number; status: string; policy: SubjectModelPolicy; message: string }>(
    `POST`, base(scope, subjectId), body)
}

export function patchSubjectModelPolicy(
  scope: SubjectScope, subjectId: number, policyId: number,
  body: { reason?: string; mode?: 'deny' | 'allow' },
) {
  return req<{ status: string; policy: SubjectModelPolicy }>(
    `PATCH`, `${base(scope, subjectId)}/${policyId}`, body)
}

export function deleteSubjectModelPolicy(scope: SubjectScope, subjectId: number, policyId: number) {
  return req<{ status: string; id: number }>(
    `DELETE`, `${base(scope, subjectId)}/${policyId}`)
}

export function undeleteSubjectModelPolicy(scope: SubjectScope, subjectId: number, policyId: number) {
  return req<{ status: string; id: number }>(
    `POST`, `${base(scope, subjectId)}/${policyId}/undelete`)
}

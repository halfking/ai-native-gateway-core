// systemConfigEnv.ts —— 敏感环境变量的两个动作客户端（2026-12-05 敏感值治理轮）。
//
// ★ 与后端 `admin/system_config_env.go` 一一对应：
//   revealEnvSecret → POST /api/admin/system-config-unified/env/reveal
//   previewEnvWrite → POST /api/admin/system-config-unified/env/write（phase=preview）
//   applyEnvWrite   → POST /api/admin/system-config-unified/env/write（phase=apply）
//
// ★ 值（明文 / 新值）**只出现在请求体里**：不进 URL、不进日志、不进审计。

import { req } from './_core'

/** EnvSourceInfo —— 一个环境变量的真实配置落点（后端 admin/env_source.go）。 */
export interface EnvSourceInfo {
  /** 部署形态：systemd-host / container / unknown */
  deployment: string
  /** systemd EnvironmentFile 指向的运行文件（容器形态为空串） */
  runtime_file: string
  /** 该 KEY 在运行文件里的行号（0 = 没有这一行 / 读不到） */
  runtime_line: number
  /** 宿主机上那份 env 文件的路径（容器形态专用；进程看不到它） */
  host_file: string
  /** 跨部署不被覆盖的那一份（宿主形态 = /etc/llm-gateway-go/env） */
  ssot_file: string
  /** 该 KEY 在 SSOT 文件里的行号 */
  ssot_line: number
  /** 文件头自述的托管方 */
  managed_by: string
  /** 本进程能否读到该文件 */
  readable: boolean
  /** 本进程能否写该文件 */
  writable: boolean
  /** 当前形态下能否直接改写 */
  direct_write: boolean
  /** 不能直改的原因 */
  reason: string
  /** 正确的修正通道 */
  remediation: string
  /** 生效时机：restart / deploy / manual */
  effective_after: string
  /** 让改动生效的命令 */
  restart_command: string
}

/** EnvVarDisplay —— 环境变量展示项。 */
export interface EnvVarDisplay {
  key: string
  value: string
  description: string
  sensitive: boolean
  /** 该变量在进程环境里真的被设置过（区别于「有默认值」） */
  set: boolean
  source?: EnvSourceInfo
}

/** EnvVarsSection —— 统一配置端点里的环境变量段。 */
export interface EnvVarsSection {
  categories: Record<string, EnvVarDisplay[]>
  total: number
  /** 敏感环境变量的动作清单 */
  sensitive: EnvVarDisplay[]
  /** 本部署形态的整体落点信息 */
  env_source?: EnvSourceInfo
}

/** EnvSecretResponse —— 明文查看的响应。 */
export interface EnvSecretResponse {
  key: string
  value: string
}

/** EnvWriteTarget —— 预览里「将要落笔的一个文件」。 */
export interface EnvWriteTarget {
  path: string
  line: number
  action: string
  writable: boolean
}

/** EnvWritePreview —— preview 阶段的响应。 */
export interface EnvWritePreview {
  key: string
  confirm_token: string
  targets: EnvWriteTarget[]
  current_masked: string
  effective_after: string
  restart_command: string
  expires_in_sec: number
}

/** EnvWriteApplied —— apply 阶段的响应。 */
export interface EnvWriteApplied {
  key: string
  written: Array<{ path: string; line: number; action: string }>
  backups: string[]
  effective_after: string
  restart_command: string
  audit_action: string
  source?: EnvSourceInfo
}

/**
 * revealEnvSecret 取某个敏感环境变量的明文。
 *
 * ★ 后端要求 super_admin、记审计、响应 no-store；本函数**不缓存**明文。
 */
export function revealEnvSecret(key: string) {
  return req<EnvSecretResponse>('POST', '/api/admin/system-config-unified/env/reveal', { key })
}

/**
 * previewEnvWrite 预览一次环境文件写入（**只读**，签发 confirm_token）。
 */
export function previewEnvWrite(key: string, value: string) {
  return req<EnvWritePreview>('POST', '/api/admin/system-config-unified/env/write', {
    key,
    value,
    phase: 'preview',
  })
}

/**
 * applyEnvWrite 凭 confirm_token 真正写入环境文件。
 */
export function applyEnvWrite(key: string, value: string, confirmToken: string) {
  return req<EnvWriteApplied>('POST', '/api/admin/system-config-unified/env/write', {
    key,
    value,
    phase: 'apply',
    confirm_token: confirmToken,
  })
}

import { req } from '../_core';

// Plugin configuration types
export interface PluginConfig {
  auth_provider: string;
  user_manager: string;
  tenant_manager: string;
  approval_provider: string;
}

export interface ProviderStatus {
  name: string;
  available: boolean;
  error: string;
}

export interface PluginConfigResponse {
  current: PluginConfig;
  available: {
    auth_providers: string[];
    user_managers: string[];
    tenant_managers: string[];
    approval_providers: string[];
  };
  status: {
    auth_provider: ProviderStatus;
    user_manager: ProviderStatus;
    tenant_manager: ProviderStatus;
    approval_provider: ProviderStatus;
  };
  source: string;
  /** ★ 1014 配套：Casdoor 参数面（masked）；未配置过 ⇒ 字段缺省。 */
  casdoor_params?: CasdoorConnectionParams;
}

export interface PluginProviderStatusResponse {
  providers: {
    auth_provider: ProviderStatus;
    user_manager: ProviderStatus;
    tenant_manager: ProviderStatus;
    approval_provider: ProviderStatus;
  };
  summary: string;
}

export interface UpdatePluginConfigRequest {
  auth_provider?: string;
  user_manager?: string;
  tenant_manager?: string;
  approval_provider?: string;
  /**
   * ★ 2026-12-03 Casdoor 参数可配置化轮（迁移 1014 配套）：
   * 段缺省 = 不碰参数；client_secret 为 "******"（masked 回显）或空串 = 保持现状。
   */
  casdoor_params?: CasdoorConnectionParams;
}

/** Casdoor 连接参数（masked 回显形态）。secret 永远不会是明文/密文。 */
export interface CasdoorConnectionParams {
  endpoint?: string;
  client_id?: string;
  client_secret?: string;
  organization?: string;
  application?: string;
  tls_skip_verify?: boolean;
  certificate?: string;
}

/** 连接测试三态结果（验收口径：连通+凭据有效 / 凭据错 / 网络不可达）。 */
export interface CasdoorConnectionTestResult {
  status: 'ok' | 'auth_failed' | 'unreachable';
  detail: string;
  endpoint: string;
  latency_ms: number;
  http_status: number;
  casdoor_msg: string;
  param_source: 'request' | 'registry';
}

export interface UpdatePluginConfigResponse {
  success: boolean;
  message: string;
  config: PluginConfig;
}

// Plugin configuration API
// 2026-11-16: 原先 import 的是不存在的 `../request`（axios 风格封装，本仓
// 从未有过该模块）⇒ vue-tsc 报 TS2307，`pnpm build` 的类型检查步骤整条失败。
// 改为本仓统一的 `req(method, path, body)`（src/api/_core.ts），端点与语义不变。
export const pluginConfigAPI = {
  /**
   * Get current plugin configuration
   */
  getConfig(): Promise<PluginConfigResponse> {
    return req<PluginConfigResponse>('GET', '/api/admin/plugin-config');
  },

  /**
   * Update plugin configuration
   */
  updateConfig(config: UpdatePluginConfigRequest): Promise<UpdatePluginConfigResponse> {
    return req<UpdatePluginConfigResponse>('PUT', '/api/admin/plugin-config', config);
  },

  /**
   * Get detailed provider status
   */
  getProviderStatus(): Promise<PluginProviderStatusResponse> {
    return req<PluginProviderStatusResponse>('GET', '/api/admin/plugin-providers');
  },

  /**
   * ★ 2026-12-03 B 桶：测试 Casdoor 连接（三态探针，无副作用）。
   * params 缺省字段回落服务端 registry 当前合并参数。
   */
  testCasdoorConnection(params: CasdoorConnectionParams): Promise<CasdoorConnectionTestResult> {
    return req<CasdoorConnectionTestResult>('POST', '/api/admin/plugin-config/casdoor/test-connection', params);
  },
};

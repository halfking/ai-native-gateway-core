# Ollama 免费模型发现集成

## 选择结论

本轮比较了三个开源、自托管模型服务项目，并选择 **Ollama** 作为第一条
FreeDiscovery 集成路径。

| 项目 | 许可证 | API 与部署特点 | 本仓适配结论 |
| --- | --- | --- | --- |
| Ollama | MIT | 本地服务，提供 OpenAI 兼容 API 子集，默认端口 11434 | 已有本地 provider catalog、探活、启动命令和 Ollama executor，改动最小 |
| vLLM | Apache-2.0 | 高吞吐 GPU 服务，支持较完整的 OpenAI 兼容接口 | 需要模型路径和 GPU 运行条件，适合作为后续 GPU 专项集成 |
| LocalAI | MIT | 多后端、多模态 OpenAI/Anthropic 兼容服务 | 本仓暂无对应 provider catalog 和探活链路，接入面更大 |

许可证判断只覆盖服务端项目。模型权重、后端和已安装模型仍须按各自
许可证与运营规则审核。

## 实现内容

- 新增 `ollama` FreeDiscovery provider preset。
- 默认地址为 `http://host.docker.internal:11434/v1`，适配网关容器访问宿主机
  Ollama。宿主机直跑网关时可以覆盖为 `http://localhost:11434/v1`。
- 预设为 keyless，所有通过本地模型过滤的 Ollama `/v1/models` 返回项按本地无
  上游费用处理。
- 对 Ollama 文档中的 `:cloud` 和 `-cloud` 模型后缀做排除，避免已登录的云端
  模型进入本地免费目录。
- ToS 初判为 `caution`。Ollama 服务端是 MIT，但模型权重和后端许可证独立，
  仍应由运营者审核。
- 所有模型归入 `ollama-local-pool`，配额估计保持为零，表示没有项目方发布的
  token 上限，不代表硬件容量无限。
- 本地候选在 OmniFree 预检中使用零值的云端配额回退，仍尊重凭据上显式记录的
  耗尽状态或校准上限。
- 扫描入口拒绝 `ollama.com` 云端域名和带 API key 的配置。除内置本地地址外，
  自定义本地端点必须显式配置 `LLM_GATEWAY_FD_PRIVATE_ALLOWLIST`，并继续经过
  现有 SSRF 防护。
- 增加 preset 元数据、keyless 请求校验、scanner wiring、模型池和配额行为测试。
- Linux Docker 需要额外提供 `host.docker.internal:host-gateway` 映射，Docker Desktop
  通常已默认提供。

## 运行方式

```bash
export LLM_GATEWAY_FD_PRIVATE_ALLOWLIST=host.docker.internal
# 在 FreeDiscovery 模板管理中选择 provider_code=ollama
# 触发 discovery 后审核 discovery_results，再导入 free_resource_catalog
```

Ollama 服务端资料：

- <https://github.com/ollama/ollama>
- <https://github.com/ollama/ollama/blob/main/docs/api/openai-compatibility.mdx>
- <https://github.com/ollama/ollama/blob/main/LICENSE>

## 边界

这次改动负责发现和导入目录项，不会自动创建本地 provider credential 或
`model_offers`。要让 `auto/*` 路由实际调用 Ollama，仍需使用现有本地 provider
注册流程，并确保 Ollama 已安装目标模型。旧种子文件中还有一处历史 Ollama
文档链接待后续统一更新，本轮没有扩大到迁移和安装器副本。

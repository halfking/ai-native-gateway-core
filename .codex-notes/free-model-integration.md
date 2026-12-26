# Checkpoint: free model GitHub research and integration

Goal: User asks in Chinese to find GitHub open-source projects related to free models, provide analysis, choose one, and integrate it into this free-model feature.

Current repo /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-codex, branch main, clean except untracked `.codex-notes/` and `.codex-selfcheck-progress.md` from prior task. Previous commit 6d0bd10d2b already pushed. Do not touch prior work.

New AGENTS replaces previous. It requires verification-before-completion, task-stop-summary before commit/push, fast-forward push, and browser-use only for UI tasks. This task is Go/backend, no browser required. Feature route suggests writing plans/TDD/subagent, and two agents were spawned.

Research sources already opened via web and should cite final response if browsing used:
- Ollama GitHub repo https://github.com/ollama/ollama (MIT, REST API)
- Ollama OpenAI compatibility https://github.com/ollama/ollama/blob/main/docs/api/openai-compatibility.mdx (OpenAI subset, local http://localhost:11434/v1, tools/streaming support, no local auth)
- llama.cpp server README https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md (lightweight C/C++, OpenAI chat/responses/embeddings, Anthropic, function calling, CPU/GPU/quantized)
- LocalAI GitHub https://github.com/mudler/LocalAI/ (MIT, multimodal, OpenAI-compatible tools, many backends, no GPU required)
- vLLM README https://github.com/vllm-project/vllm/blob/main/README.md (Apache-2, high-throughput OpenAI-compatible, many architectures, heavier GPU-oriented)
- vLLM OpenAI server docs https://github.com/vllm-project/vllm/blob/main/docs/serving/online_serving/openai_compatible_server.md (API key does not protect every endpoint, reverse proxy needed)
- TGI search result says archived/read-only as of Mar 21 2026, avoid new integration
- LiteLLM pyproject https://github.com/BerriAI/litellm/blob/main/pyproject.toml (MIT, Python proxy)

Agent `/root/github_research` recommends Ollama first free provider, default qwen3:8b/4b, because MIT, local REST/OpenAI compatibility, no key, simple self-host. Agent `/root/repo_architecture` found repo already has complete OmniFree/FreeDiscovery chain and recommends adding OpenAI-compatible provider preset/template rather than changing provider client. Existing Ollama local provider support already exists (`provider/catalog`, `admin/local_provider.go`, discovery, local registration), so a new free-model integration should likely be `domains/freediscovery/presets.go` preset for Ollama or a new seed/catalog entry. Need decide whether integration means new Ollama preset in OmniFree or a LocalAI preset. Ollama is already supported locally, making it lowest risk and valuable for OmniFree.

Architecture facts from agent:
- `domains/freediscovery/presets.go` `builtinPresets` currently groq, openrouter, google-ai-studio, siliconflow, zhipu. Add a provider preset here. ProviderPreset fields ProviderCode, DisplayName, BaseURL, APIType, APIKeyEnv, TosURL, TosVerdict, TosNotes, FreeOf, PoolKeyOf, QuotaEstimator.
- OpenAI-compatible preset uses DiscoveryEngine HTTPScanner to scan `{base}/models`; results go discovery_results, scheduler imports to free_resource_catalog.
- `domains/freediscovery/provider_scanner.go` uses safehttpclient. Internal/private URLs require `LLM_GATEWAY_FD_PRIVATE_ALLOWLIST`.
- `cmd/gateway/main.go` only wires OmniFree resolver/tracker when `OMNIFREE_ENABLED=true`; discovery admin/scheduler depends on ProviderTemplatesProvisioned(). `internal/omnifree/seed.go` embeds free_resource_catalog.json, auto_combo_templates.json, keyless_providers.json, SeedIfMissing, but main.go may not call SeedIfMissing. Verify before changing.
- `domains/streaming/handler_autocombo.go` resolves auto/<combo> to provider candidates, quota preflight, normal executor.
- `provider/catalog/schema.go` supports provider catalog metadata.

Existing `domains/freediscovery/presets.go` opened. Current presets are external free tiers. For Ollama preset, local keyless endpoint likely `http://127.0.0.1:11434/v1`, APITypeOpenAICompletions, APIKeyEnv empty, ToS URL GitHub/terms, verdict `ok` or `caution`, FreeOf should only accept all discovered models because local inference has no upstream per-token charge, QuotaEstimator 0, perhaps PoolKeyOf returns `ollama-local-pool` to represent host-local capacity. Need inspect `APIType` enum and scanner behavior, preset tests, template provisioning, and main startup wiring.

Important repo search facts: existing local Ollama catalog migration `sql/migrations/startup/671_local_provider_catalog.sql`; local registration script `scripts/local-models/register-local-provider.sh`; provider catalog protocol `ollama-native`; discovery local context uses `/api/show`; admin local service supports ollama and vllm. Do not duplicate local provider protocol if preset can use OpenAI-compatible endpoint.

Next steps:
1. Fresh context read this note.
2. Inspect `domains/freediscovery` tests/APIType/scanner and `cmd/gateway/main.go` for SeedIfMissing call. Inspect `free_resource_catalog.json` and template schema.
3. Implement minimal Ollama OmniFree preset plus tests/docs, likely add one preset unit test. Consider explicit opt-in env/base URL to avoid scanning localhost by default. `BaseURL` static may be problematic because discovery scanner does external HTTP. Maybe better preset is cloud `ollama` with `https://ollama.com/v1` and API key env `$OLLAMA_API_KEY`, but user wants free and local Ollama is keyless. Existing private allowlist needed for local endpoint.
4. Use TDD: add test expecting preset code/metadata and free rule, run red, implement, gofmt, focused tests. Add README/docs analysis with candidate table and selection rationale.
5. Ensure task-stop summary with baseline/full changed files/verification. Commit/push main if implementation completed. Do not deploy unless user explicitly asks in this new request (they ask integration, no explicit 211 deployment).
6. Use web citations in final response. Disclose assumptions and any unresolved runtime requirement (Ollama must be installed and model pulled, `OMNIFREE_ENABLED`, private allowlist, license of chosen model checkpoint).

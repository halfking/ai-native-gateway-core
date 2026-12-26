# Research checkpoint

Goal: research GitHub open-source free-model projects and recommend one for this gateway. User request is current [thread user message immediately before AGENTS update].

Findings: Ollama MIT, local REST and OpenAI-compatible http://localhost:11434/v1, local calls need no auth, supports chat/stream/tools subset. llama.cpp MIT, lightweight CPU/GPU quantized server with OpenAI chat/responses/embeddings and function calling. LocalAI MIT Go OpenAI shim, many backends and no GPU, larger operational surface. vLLM Apache-2.0 high-throughput OpenAI server, heavier GPU deployment and endpoint auth caveat. HuggingFace TGI Apache license but GitHub repo archived Mar 21 2026, avoid new integration. Qwen3 open weights Apache-2.0, 0.6B-235B and works with Ollama/vLLM/llama.cpp. DeepSeek-R1 repo/weights MIT but full 671B, distills 1.5B-70B with base-license caveats.

Key repo state: Ollama integration already exists. sql/schema/02-seed.sql seeds provider_catalog/providers code ollama, kind local/self_host, base_url http://{host}:{port}/v1, /models. Protocol normalization, local runtime and executor_ollama.go exist. FF_OLLAMA_NATIVE intentionally defaults false because cmd/gateway/main_config.go and settings/p4_feature_flags.go document IR protocol openai-chat vs catalog openai-completions mismatch that causes 501. Recommend first feature reuse existing Ollama OpenAI-compatible path, add opt-in built-in free provider/model bootstrap/discovery (likely qwen3:4b or qwen3:8b depending hardware), avoid native flag until vocabulary wiring fixed.

Sent detailed findings and source links to parent /root via collaboration.send_message. No code changes. Next: parent likely implements feature after deciding scope, may need tests/docs/deployment.

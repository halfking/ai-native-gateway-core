# AI Native Gateway

> The AI-native LLM gateway: not just a proxy — a **management plane and session governance platform** for enterprise AI traffic.

[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8.svg)](https://golang.org)
[![Version](https://img.shields.io/badge/version-2.6.x-green.svg)](CHANGELOG.md)

**English** | [简体中文](README.zh-CN.md) | [繁體中文](README.zh-TW.md) | [日本語](README.ja.md) | [Deutsch](README.de.md) | [Français](README.fr.md) | [Español](README.es.md) | [العربية](README.ar.md)

[Quick Start](#-quick-start) • [Core Values](#-four-core-values) • [Architecture](#-architecture-at-a-glance) • [Session Governance](#-session-governance) • [Feature Preview](#-product-feature-preview) • [Comparison](#-differentiation--comparison) • [Roadmap](ROADMAP.md)

---

## What is AI Native Gateway?

AI Native Gateway is an **open-source, self-hosted, AI-native LLM gateway** built for the era of AI agents and "vibe coding". It does far more than forward requests: it **classifies, routes, governs, audits, and bills** every token that flows through your organization.

- **Protocol Normalization**: OpenAI, Anthropic, Gemini, and Responses API compatibility — one endpoint for every model
- **Intelligent Two-Layer Routing**: L1 picks the model (task classification → 4-dimension channel-quality scoring), L2 picks the credential (tier fallback → billing round → P2C scoring → execute / circuit-break)
- **Session Governance**: sticky sessions, full-content session replay, automatic prompt compression, and 4-tier data lifecycle — the conversation, not just the request, is a first-class managed object
- **Multi-Tenancy**: PostgreSQL RLS-enforced tenant isolation on 90+ tables, with per-tenant quotas, metering, and MaaS billing
- **Credential Management**: multi-credential pools with fingerprint disguise, adaptive probing, and automatic circuit-breaking
- **Model Credibility (anti-dilution)**: passive timing fingerprints from real traffic (TTFT / inter-token distribution / throughput vs per-credential baselines) + active probes + peer-parity scoring detect upstream model swaps and same-family downgrades — zero extra requests, impossible to evade
- **Observability**: real-time request streams, routing analytics (heatmap + Sankey), cost tracking, OTel + Prometheus
- **Privacy**: 100% private deployment — all data stays inside your infrastructure

Built with **Go + PostgreSQL + Redis**, running today in production on k3s (dual instances sharing a single PostgreSQL schema). Designed for organizations that need full control over their AI infrastructure.

---

## ✨ Four Core Values

| Value | What customers get |
|-------|--------------------|
| **Secure** | AI Guardrails · DLP · Inline Interception · Vibe Coding governance · SIEM/SOAR integration |
| **Stable** | Multi-cloud orchestration · Circuit breaker with automatic recovery · 99.9% SLA target |
| **Low Cost** | Semantic cache · Auto-routing (cost/quality policies) · Token metering · Prompt compression |
| **Enterprise Integration** | MCP tool gateway (shipped) · API Hub asset center (roadmap) · Full-chain audit · SIEM/SOAR |

## 🏗️ Three Product Pillars

| Control | Govern | Secure |
|---------|--------|--------|
| ✅ Token usage metering | 🔨 API Hub asset center | 🔨 Model Armor |
| ✅ Intelligent routing + sticky sessions | 🔨 Auto-discovery | 🔨 Sensitive Data Protection (SDP) |
| ✅ Semantic cache + Funnel | 🔨 SpecBoost smart enrichment | 🔨 Adversarial prompt defense |
| ✅ Full-chain audit + OTel | ✅ Multi-tenant RLS (L1 = 0) | ✅ SIEM/SOAR integration |
| ✅ MaaS billing | | |

✅ = Shipped &nbsp;·&nbsp; 🔨 = On the roadmap

## 🎯 Capability Matrix

| Layer | What you get |
|-------|--------------|
| **Protocol** | OpenAI / Anthropic / Gemini / Responses compatible + SSE streaming relay with integrity checks |
| **Tools (MCP)** | Built-in MCP service gateway: stateless JSON-RPC data plane (`POST /mcp`) + control plane (adapters / tools / agents / skills / credentials / approvals) + per-tool ACL, schema validation, sensitivity approvals, rate limits, circuit breaker, output redaction, audit & SIEM export — see [docs/mcp-gateway/](docs/mcp-gateway/) |
| **Routing** | Two-layer routing (model → credential) + sticky sessions + auto-routing with cost/quality policies |
| **Multi-Tenancy** | Identity tunneling (virtual IP/MAC/ClientID) + credential pools + RLS on 90+ tables |
| **Traffic Governance** | Token rate limiting (TPM/RPM) + semantic cache + prompt compression + sliding-window algorithms |
| **Audit** | Full-chain audit + DLQ + disk fallback + OTel + Prometheus |
| **Credentials** | Multi-credential + fingerprint pool + adaptive probing + manual disable |
| **Plugin Runtime** | Supervisor-managed plugin lifecycle (install / health / reverse-proxy / static SPA). **In production the root `plugin-runtime` Supervisor starts processes** — the submodule `plugin-runtime/supervisor` ResourceLimiter (cgroup v2 / macOS soft limits) is **not** on that path unless/until Supervisors are merged. See [plugin-runtime/supervisor/README.md](plugin-runtime/supervisor/README.md). |
| **Operations & Pricing** | Versioned per-model pricing (one price per model × billing mode, validity windows auto-close the previous period, price-change history) · Marketing: plans / booster packs / coupons / discount & gift campaigns · Market-price intel pipeline (scheduled crawl → one-way reference sync → retail-vs-market comparison, never routed back) · Stats reconciliation gate (late-row resweep) — see [docs/运营体系方案总结.md](docs/运营体系方案总结.md) |
| **Deployment** | Dual instances (Docker + k3s NodePort) sharing a single PostgreSQL schema |

See the [Architecture at a Glance](#-architecture-at-a-glance) section below, or the full [Architecture Diagram Collection](docs/architecture-diagrams.md) for details.

---

## 🏛️ Architecture at a Glance

One Go process (`cmd/gateway`) hosts the **data plane, control plane, and admin UI on a single mux** (h2c: HTTP/1.1 + HTTP/2 on one port). PostgreSQL holds durable facts (RLS-isolated, monthly-partitioned); Redis holds hot state (routing, limits, sticky sessions). The same `storage` interfaces back both **full mode** (PG + Redis) and **lite mode** (SQLite + local files — zero external dependencies, single binary).

```mermaid
graph TB
    AGENT["AI Agent / IDE / Apps"] -->|"OpenAI / Anthropic / Gemini/Responses · HTTP + SSE"| GW
    ADMIN["Admin Browser"] -->|"/admin + /api/admin/*"| GW
    subgraph GW["cmd/gateway — single Go process"]
        DP["Data plane<br/>auth → protocol/IR → routing → dispatch → upstream relay"]
        CP["Control plane<br/>Admin API + embedded Vue SPA"]
        BGW["Background workers (~80 goroutines)<br/>probe / cleanup / stats / partitions"]
    end
    GW --> PG[("PostgreSQL 14+<br/>durable facts · RLS 90+ tables · partitions")]
    GW --> RD[("Redis 7+<br/>URSM state · limits · sticky · session hot state")]
    DP -->|"IR conversion + vendor field strip"| P["LLM Providers<br/>OpenAI / Anthropic / Gemini / domestic"]
    CP -.->|"signed outbox events"| ASM["ai-session-manager<br/>session projection / analytics"]

```

**Request pipeline (v1 production path, sole execution route since 2026-08)**:

```text
HTTP/SSE → middleware chain → protocol/IR normalization → session assignment
  → (model=auto: L1 model selection) → resource prep (semantic cache / prompt compression)
  → Executor (attempt budget) → dispatch queues (global → model → credential)
  → Router (tier / health / sticky filters + URSM v2 state + P2C scoring)
  → resource gates (fingerprint slot / concurrency / RPM)
  → upstream relay (0 internal retries; pre-first-byte failover only adds attempts)
  → SSE write-back with integrity checks
  → request_logs + usage ledger (canonical facts)
  → onPersisted hooks: session V2 shadow write · session_dim upsert · ASM outbox
```

**Repository layout**

| Path | Role |
|------|------|
| `cmd/gateway/` | Composition root — single-binary production entry (data + control plane) |
| `domains/` | 83 DDD domains — `streaming`, `dispatch`, `credential`, `session`(+v2), `ursm`, hooks, security… |
| `admin/` + `web/` | Admin REST API + Vue 3 + TypeScript SPA (Element Plus, ECharts) |
| `web-mobile/` | Mobile frontend (Vue 3 + TypeScript) — second production UI; deploy refuses to run without its `dist/` build |
| `bg/` | Background workers — probing, lifecycle cleanup, stats aggregation, partition maintenance |
| `storage/` | Dual-mode storage factory (`full`: PG+Redis / `lite`: SQLite+files+in-proc KV) |
| `internal/` | Cross-cutting infra — IR, vendor strip, session mirror, outbox, telemetry… |
| `sql/migrations/` + `db/migrations/` | Idempotent migrations (startup series currently at 1015) |
| `installer/` | Standalone cross-platform installer / upgrader module |
| `scripts/`, `deploy/` | Build, deploy, mirror, and verification tooling |

Scale snapshot (2026-12-19 code scan @2e6dbb126f): **8,146 Go files · 4,851 test files · 1,400 migration SQLs · 83 domain packages · 73 binaries** under `cmd/` (file counts exclude `vendor/` and `installer/`; migration SQLs = full `sql/migrations/` tree; binaries = packages under `cmd/` per `go list`, of which 71 have a `main.go`; the previous snapshot `@f8e5499f4` claimed 7,879 / 4,700 / 1,398 / 83 / 71 and reproduced exactly under these criteria, so it was replaced rather than patched — define the criterion before comparing numbers).

**Deeper reading**

- [Architecture Diagram Collection](docs/architecture-diagrams.md) — full Mermaid set: context, containers, request chain, two-layer routing, storage, deployment, workers
- [Evidence-graded Architecture](docs/03-design/01-architecture/architecture/ARCHITECTURE.md) — internal authority doc (CURRENT / SHADOW / PARALLEL grading, snapshot 2026-10-01)
- [Session Lifecycle](docs/session-lifecycle.md) — session from first request to archival, fully diagrammed
- [Runtime Request Flow](docs/03-design/01-architecture/architecture/runtime-request-flow.md) · [Routing & State](docs/03-design/01-architecture/architecture/routing-and-state.md)

---

## 🔌 Extensibility

The gateway is built to be extended by its users.

- **Process plugins** ✅ — a plugin is any executable that speaks HTTP over a Unix socket and ships a `plugin-manifest.json`. The runtime installs it, verifies its ed25519 signature (`LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY`), starts and health-checks it, proxies its API, mounts its admin pages and settings form, and enables it per license module. Plugins get read capabilities: `session.read`, `analytics.read`, `body.fetch`, `policy.serve`, `events.ingest`, `error-remediation`. Examples: `plugins/hello`, `plugin-runtime/testdata/hello-plugin`, `cmd/upstream-cooldown-plugin`.
- **In-code extension** ✅ — response interceptor chain (`domains/hooks/response`), HTTP middleware chain (`middleware/`), hot-reloaded settings (`hotconfig`, 30 s).
- **Roadmap** 🔨 — write capabilities for plugins (mutate / block / tool execution) once the sandbox ships; 16-phase in-process extension points (`extpoints/`) on the main path; plugin SDK.

See [plugin-runtime/supervisor/README.md](plugin-runtime/supervisor/README.md).

---

## 🧠 Session Governance

Most gateways treat every request as an isolated event. AI Native Gateway treats the **session** as the unit of governance — because in the age of coding agents and long-running assistants, one "request" is rarely the whole story.

- **Sticky Session Binding**: sessions are pinned to credentials so conversation context survives model and failover switches — no silent context loss mid-task
- **Session-Level Audit & Replay**: full system prompts and responses are retained and replayable per session (13,000+ sessions live in production), covering task type, client model, outbound model, provider, tokens, latency, and end reason — slice by key / tenant / time range for troubleshooting and compliance
- **Automatic Prompt Compression**: when a request approaches the provider's real context window (~80% trigger), message-level compression runs before dispatch — long agent sessions fit smaller windows instead of failing. Every compression event (strategy, threshold, before/after sizes) is recorded on the request
- **Session Metadata Intelligence**: automatic work-type tagging (27 work types), project attribution, and title extraction turn raw traffic into searchable knowledge
- **Identity Tunneling**: agent traffic is attributed via virtual IP/MAC/ClientID so multi-tenant isolation holds even when many agents share one egress
- **4-Tier Data Lifecycle**: hot (0–7 d) / warm (7–30 d) / cold (30–90 d) / expired (>90 d) with archive preview — "here is exactly what will move" before you execute

How a session actually flows through the gateway — three-layer model (Redis hot state / `request_logs` canonical facts / Sessions V2 shadow tables), ID assignment, per-turn sequence, sticky binding, compression, and archival — is fully diagrammed in [Session Lifecycle](docs/session-lifecycle.md).

---

## 🎛️ Product Feature Preview

All modules below are shipped and running in the k3s production deployment. Screenshots are captured from a live local deployment (1728×1050, after full data load).

### Dashboard — Real-Time Request Stream

![Dashboard Request Stream](docs/assets/screenshots/dashboard-request-stream.png)
*Live request stream grouped by processing queue, with dispatch-chain stats (in-flight, p50/p95 latency, node availability) and per-model node health*

### Statistics Board — Usage & Cost at a Glance

![Statistics Board](docs/assets/screenshots/dashboard-board.png)
*Board tab of the dashboard: hero metrics (requests / tokens / cost / credits charged), RPM · TPM · latency, key/model/provider counts, and the provider cost & procurement section — the fee-settlement view embedded in the board (captured 2026-10, v2.5.8)*

### Fee Settlement — Provider Cost & Procurement

![Provider Cost Settlement](docs/assets/screenshots/provider-cost-settlement.png)
*Provider cost cards (window cost, credits charged, balance/plan) and the per-provider usage table — requests, tokens, cost (USD), credits, success rate — settlement-grade cost accounting inside the statistics board, exportable to Excel*

### Routing Panorama — Two-Layer Routing, Fully Observable

![Routing Panorama](docs/assets/screenshots/routing-panorama.png)
*L1 model selection (task classification → 4-dimension channel-quality scoring → profile lock) + L2 credential selection (model resolution → tier fallback → billing round → P2C scoring → execute / circuit-break). Task×model heatmap answers "which model for which task"; Sankey flow shows the final destination of 14,000+ live requests (task → model → provider)*

### Credential Monitor — Multi-Source × Multi-Credential Health

![Credential Monitor](docs/assets/screenshots/credential-monitor.png)
*A live 2-D availability matrix (19 credentials × 18 models in production) shows at a glance which credential breaks which model. Per-credential P95 latency, 1-hour sliding-window success rate, and concurrency slot usage. Fingerprint pool (42 User-Agents, 35 Accept-Language variants) + adaptive probing dodge upstream risk control automatically — failures trip the breaker, no human in the loop*

### Work-Type Configuration — Task Auto-Classification

![Work Types](docs/assets/screenshots/work-types.png)
*Task auto-classification (27 work types) with 24h distribution, top models, and routing decision stats — configurable per work type in the admin UI*

### Free Resource Pool

![Free Pool](docs/assets/screenshots/free-pool.png)
*Free-model resource pool: bring-your-own keys, provider templates (Groq, Google AI Studio, OpenRouter, SiliconFlow, Zhipu), and per-model routing priority*

### Request Session Detail — Full-Chain Forensics

![Request Detail](docs/assets/screenshots/request-detail.png)
*Full request inspection: Q&A replay, dispatch waterfall, routing & retry trail, trace, compression/masking record (note the masked API key `sk-****`), token & cache stats*

---

## 🧩 Multimodal & Text Refinement APIs

Beyond chat, the gateway exposes OpenAI-compatible multimodal and text-refinement
endpoints. All of them route through the same credential/routing/failover plane,
and all of them run happily on **local models** (ollama / whisper.cpp — see the
`local-*` provider catalog entries):

| Endpoint | Purpose | Upstream shape |
|---|---|---|
| `POST /v1/embeddings` | Embeddings (4096-dim `qwen3-embedding:8b` supported) | OpenAI-compatible |
| `POST /v1/audio/transcriptions` | ASR (whisper large-v3 / large-v3-turbo via whisper.cpp, cloud ASR too) | multipart in, JSON/SSE out |
| `POST /v1/audio/speech` | TTS (`tts-macos-say` shim over macOS `say`, cloud voices too) | JSON in, audio out |
| `POST /v1/audio/refine` / `analyze` | ASR post-processing (punctuation/ITN, rolling meeting analysis) | loopback chat |
| `POST /v1/summarize` | **Content/session summaries** — short text renders in one call; long text runs a map→reduce→render meeting-minutes pipeline | loopback chat |
| `POST /v1/summarize/title` | ≤20-char action-verb titles with entity picks and banned-opening filtering | loopback chat |
| `POST /v1/classify` | Task classification against a controlled vocabulary (custom vocab via request) | loopback chat |
| `POST /v1/images/generations` / `videos/generations` | Image / video generation | provider-native |

Example — a meeting-minutes summary over a local model:

```bash
curl https://<gateway>/v1/summarize \
  -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{"model":"qwen3.8:27b-mlx","map_model":"qwen2.5:7b","text":"...long transcript...","style":"minutes"}'
```

The response carries `engine`: when **ai-session-manager** (the gateway's
session-operations plugin) is online, long summaries are delegated to its
on-demand agent endpoint (`POST /api/v1/summarize`, grounded minutes with
verbatim quotes) and `engine` reads `asm`; when ASM is offline or fails, the
gateway transparently falls back to its own pipeline and `engine` reads
`gateway`. Both engines run local models, so complex summaries stay on local
compute either way. Configure the delegation with
`LLM_GATEWAY_ASM_BASE_URL` (+ optional `LLM_GATEWAY_ASM_PLUGIN_ID`,
`LLM_GATEWAY_ASM_TIMEOUT`).

---

## 🚀 Quick Start

### Interactive Installer (Recommended for First-Time Users)

We provide an **interactive TUI installer** for Linux/macOS/Windows with complete setup automation.

#### 🖥️ TUI Installer (Terminal UI) — ✅ Production Ready

**Download** (Version 2.6.22):
- **Linux** (amd64): [llm-gateway-installer-linux-amd64](https://files.kxpms.cn/release/llm-gateway-go/2.6.22/install/linux/llm-gateway-installer-linux-amd64) (15 MB)
- **Windows** (amd64): [llm-gateway-installer-windows-amd64.exe](https://files.kxpms.cn/release/llm-gateway-go/2.6.22/install/windows/llm-gateway-installer-windows-amd64.exe) (12 MB)
- **macOS** (arm64/M1+): [llm-gateway-installer-darwin-arm64](https://files.kxpms.cn/release/llm-gateway-go/2.6.22/install/darwin/llm-gateway-installer-darwin-arm64) (11 MB)
- **macOS** (amd64/Intel): [llm-gateway-installer-darwin-amd64](https://files.kxpms.cn/release/llm-gateway-go/2.6.22/install/darwin/llm-gateway-installer-darwin-amd64) (15 MB)

**Alternative**: Clone from source: `installer-gui/cmd/tui` (zero dependencies)

```bash
# 1. Navigate to installer directory
cd installer-gui

# 2. Build the TUI installer (binary lands in dist/)
go build -o dist/llm-gateway-installer-tui ./cmd/tui/

# 3. Run the installer
./dist/llm-gateway-installer-tui

# 4. Follow the interactive wizard:
#    - Choose Lite (SQLite) or Full (PostgreSQL) mode
#    - Configure ports and admin password
#    - Automatic database initialization
#    - System service registration
#    - Post-install health checks (L0-L2)
```

**Features**:
- ✅ **Lite Mode**: SQLite single-node deployment (< 3 min)
- ✅ **Full Mode**: PostgreSQL production deployment (< 6 min)
- ✅ **Cross-Platform**: Windows/macOS/Linux service management
- ✅ **Auto-Verification**: Database connectivity + API health checks

#### 🖼️ GUI Installer (Windows / macOS) — ✅ Production Ready

**Download** (Version 2.6.22):
- **Windows** (amd64): [LLM-Gateway-Installer.exe](https://files.kxpms.cn/release/llm-gateway-go/2.6.22/gui/windows/LLM-Gateway-Installer.exe) (16 MB)
- **macOS** (Universal): [llm-gateway-installer.app](https://files.kxpms.cn/release/llm-gateway-go/2.6.22/gui/darwin/llm-gateway-installer.app/) (26 MB, supports Intel & Apple Silicon)

**Features**: Same as TUI, but with native graphical user interface for Windows and macOS.

---

### Manual Installation (For Advanced Users)

#### 📦 Package Manager

```bash
# Ubuntu / Debian
sudo apt-add-repository ppa:kxpms/llm-gateway
sudo apt-get install llm-gw-installer

# CentOS / RHEL
sudo dnf copr enable kxpms/llm-gateway
sudo dnf install llm-gw-installer

# macOS Homebrew
brew install kxpms/tap/llm-gateway-installer

# npm (for developers) — pending first publish; until then install from source:
npm install -g ./npm/llm-gw-installer
# (after first publish: npm install -g @kaixuan/llm-gw-installer)
```

#### 🎯 Installation Features

✅ **Interactive Setup Wizard**
- Platform-specific GUI (Windows/macOS) or TUI (Linux)
- Auto-detect Docker & system requirements
- Real-time form validation

✅ **Two Deployment Modes**
- **Lite** (default): SQLite-based, single binary, < 30s startup, great for demos
- **Full** (production): PostgreSQL + Redis, multi-replica ready, complete feature set

✅ **Configuration & Security**
- Interactive port & path selection
- Auto-generated strong passwords (or bring your own)
- Automatic License activation (trial / online / offline)

✅ **Post-Install Verification**
- Auto-run health checks (containers, database, endpoints)
- One-click open to admin dashboard: `http://localhost:8781`
- Installation report saved for troubleshooting

**📖 Full installer documentation**: See [docs/INSTALLER_COMPREHENSIVE_PLAN.md](docs/INSTALLER_COMPREHENSIVE_PLAN.md) for complete flow, [docs/INSTALLER_UI_UX_DESIGN.md](docs/INSTALLER_UI_UX_DESIGN.md) for UI/UX details.

---

### Install from Source (one command, two scales)

Every install method below is available **from this source tree** — clone and go, no
release bundle required. The entry point asks which *scale* you want before it does
anything, so you never end up with a stack you didn't intend:

| Scale | Storage | Use case |
|-------|---------|----------|
| **`lite`** | SQLite, single process | single host, intranet, evaluation, CI |
| **`full`** | PostgreSQL + Redis | production, multi-replica, high concurrency |

```bash
git clone https://codeup.aliyun.com/kaixuan/official-deploy/llm-gateway-go.git
cd llm-gateway-go

# Interactive: probes your machine, asks lite vs full, then installs
bash install.sh            # macOS / Linux / Windows(Git Bash)
.\install.ps1              # Windows PowerShell
install.bat                # Windows CMD
```

> **Update ≠ fresh install**: re-running `install` against a directory that already
> has an `.env` **reuses it** (existing secrets/keys are preserved, missing entries
> are generated) and the DB step only applies pending migrations — a schema ledger
> that is already populated skips the baseline triple. Use `install --fresh-config`
> to reset config deliberately. See `installer/README.md` for the full
> update-vs-install contract.

Not sure what your machine can do? Ask it first — nothing is downloaded or written:

```bash
bash install.sh doctor      # what is available here
bash install.sh version     # what version you have + how to get updates
```

#### Pick a channel explicitly

| Channel | Command | Notes |
|---------|---------|-------|
| Source build | `bash install.sh --channel source` | `go build` from this tree; needs Go, no registry |
| Go ecosystem | `go install github.com/kaixuan/llm-gateway-go/installer/cmd/llm-gw-installer@latest` | canonical Go install |
| npm (from source) | `npm install -g ./npm/llm-gw-installer` | from this source tree — no registry, no Go; needs Node ≥ 18 |
| npm (registry) | `npm install -g @kaixuan/llm-gw-installer` | pending first publish; until then use the row above |
| Release binary | `bash install.sh --channel binary` | uses the bundled `llm-gw-installer-<os>-<arch>` |
| Official one-liner | `bash install.sh --channel maintain` | `curl … \| bash`, always the newest published artifact |

#### Install from source with npm

The npm channel is **source-tree first**: inside a cloned repository it installs
the in-tree launcher package (`npm/llm-gw-installer`) and never touches the npm
registry — no Go toolchain required, only Node ≥ 18:

```bash
cd llm-gateway-go   # the tree you cloned above

# launcher from the in-tree package …
npm install -g ./npm/llm-gw-installer

# … or let the bootstrap do it (auto-prefers the local package in-tree)
bash install.sh --channel npm --mode lite
```

Afterwards `llm-gw-installer install --mode lite|full` runs an installer binary
already on this machine when there is one — e.g. the output of `bash install.sh
build`, which lands in `~/llm-gateway/bin/` — and otherwise hands over to the
official installer one-liner for your platform. `doctor` and `version` are
claimed by the **bootstrap** itself, not passed through: they answer "what can
this machine install" and "what version do I have and how do I get updates",
which is the more useful question before you have an installer or when
discovering why a command failed.

For automation and CI where the installer itself needs `--force` overrides and
`--yes` non-interactive answers, **always pass them before the subcommand**:

```bash
llm-gw-installer --force --yes install --mode lite
```

#### Option A: Docker Compose (recommended, < 10 minutes)

```bash
# Full mode (PostgreSQL + Redis): self-contained local stack, NOT for production
docker compose -f docker-compose.quickstart.yml up -d

# Full mode (PostgreSQL + Redis) with an EXTERNAL PostgreSQL + monitoring stack:
# docker-compose.yml only defines llm-gateway/prometheus/grafana and REQUIRES
# LLM_GATEWAY_DATABASE_URL to be set; the image ships config.example.yaml
# (storage_mode: "full"), so this is not the SQLite/lite stack.
docker compose -f docker-compose.yml up -d
```

Navigate to `http://localhost:8781/admin` for the web UI (default credentials
printed in startup logs). By default:

- **Full mode**: API on `localhost:8781`, PostgreSQL on `5432`, Redis on `6379`
- **Lite mode**: API on `localhost:8781`, data persisted in `./data/llm-gateway.db` (SQLite), with `./data/session_bodies`, `./data/cache` and `./data/request_logs` alongside it — see `lite_storage` in `config.example.yaml`

#### Option B: Build from source

```bash
# 1. Install dependencies
#    PostgreSQL 14+ (full mode) or none (lite mode)
#    Redis 7+ (full mode only)
#    Go 1.27+

# 2. Configure
cp .env.example .env
# Edit .env: set DB credentials and LLM_GATEWAY_STORAGE_MODE=full or lite
# (LLM_GATEWAY_MODE is a different knob — the admin UI work mode, simple|expert)

# 3. Build & migrate
go build -o llm-gateway cmd/gateway/main.go
./llm-gateway migrate up

# 4. Run
./llm-gateway serve
```

Navigate to `http://localhost:8781/admin` to onboard your first credential and
test a request.

---

### Installer — One-click Deployer (`installer/`)

A standalone Go module in the `installer/` tree provides:

- **Cross-platform**: Linux (x64/arm64), macOS (Intel/Apple Silicon), Windows 10+
- **Self-contained**: embeds migrations, default configs, health checks, and rollback
- **Idempotent**: re-run to upgrade; existing secrets and config are preserved
- **Full & Lite modes**: PostgreSQL+Redis (`full`) or SQLite+local files (`lite`)

```bash
cd installer
go run cmd/llm-gw-installer/main.go install --mode full
# or: go run cmd/llm-gw-installer/main.go install --mode lite
```

Output: a fully configured `~/llm-gateway/` installation with systemd/launchd
service, CLI tools, and health probes — production-ready in under 5 minutes.

The installer's own README ([installer/README.md](installer/README.md)) covers:

- Upgrade path (`install` on an existing directory preserves secrets/config and
  applies pending migrations only)
- Environment probing (`doctor` pre-flight check)
- Rollback (`upgrade --action rollback`)
- Multi-environment deploys (custom install dirs, env vars, alternate DB targets)

The same installer is available as:

1. **npm from source**: `npm install -g ./npm/llm-gw-installer` (no registry
   needed); the registry package `@kaixuan/llm-gw-installer` is pending first
   publish and 404s until then — either way it unpacks a binary
   built for your platform
2. **Go ecosystem**: `go install
   github.com/kaixuan/llm-gateway-go/installer/cmd/llm-gw-installer@latest`
3. **Official one-liner** (maintained build):
   `curl -fsSL https://download.kxpms.cn/llm-gateway-go/latest/install.sh | bash`

All three routes land at the same binary; pick the channel that fits your tooling.

The npm distribution carries binaries for every target — it auto-selects the
right one on first run, no compile step required. If you are already inside the
source tree, the in-tree `npm/llm-gw-installer` package is auto-preferred (zero
network, zero registry) and skips the official bundle entirely.

---

## ⚙️ Configuration

### Site Domain (`LLM_GATEWAY_SITE_DOMAIN`)

The gateway supports a sibling LLM service (internally called `freellm`) that
can share SSO tickets and answer requests forwarded from the main gateway. Set
`LLM_GATEWAY_SITE_DOMAIN` (e.g. `kxpms.cn`) and the gateway derives the
sibling's public address as `https://freellm.<domain>`.

> ⚠️ **The derived host must actually serve the sibling** (2026-12-04 245 incident): `LLM_GATEWAY_SITE_DOMAIN` only tells the gateway **how to spell** the sibling address (`https://freellm.<domain>`); it does **not** make that host serve the sibling service. On 245 the public domain is `llmgo.kxpms.cn` while the sibling actually lives at `freellm.itestu.cn` — deriving from `kxpms.cn` produced `freellm.kxpms.cn`, which resolves to 252 where **no such vhost exists** (curl exit 000 = dead link), so the SSO entry silently failed. **When the sibling is not under your declared domain, set `FREELLMAPI_PUBLIC_URL` explicitly** — and after any domain change, check the startup log line `freellm landing: <url> (source: …)` (added in the L357 round): the printed URL is the exact one requests will use; curl it once to confirm it answers (302/200) before declaring the deploy healthy.

Interaction checklist (sibling integration):

- Gateway uses that URL to construct redirect/landing links ✓
- Sibling ticket exchange establishes `flm_session` ✓
- Sibling needs **its own** `SITE_DOMAIN` env var — set it to match the
  gateway's value or its true public host
- When the sibling is on a different domain, explicitly override
  `FREELLMAPI_PUBLIC_URL` and confirm the printed startup line matches reality

The sibling itself is a separate service; the gateway just needs to know where
it lives. If you are not using sibling integration, skip this configuration.

---

## 📐 Differentiation & Comparison

### vs. Generic AI Gateways

AI Native Gateway is **not** a protocol proxy. It is a **management plane** for
enterprise AI traffic — sessions, not requests, are the first-class object.

| Feature | Generic proxy | AI Native Gateway |
|---------|---------------|-------------------|
| **Session stickiness** | No session concept | Full session replay + sticky credentials |
| **Automatic compression** | No | Message-level compression at ~80% context window |
| **Model credibility** | No | Passive timing fingerprints detect upstream swaps |
| **Multi-tenancy** | Shared keys | RLS-enforced per-tenant isolation on 90+ tables |
| **Full-chain audit** | Access logs only | System prompts + responses + compression/masking events |
| **Cost attribution** | Key-level only | Per-tenant, per-session, per-work-type cost tracking |

### vs. Named Alternatives

We respect every project in the AI infra space. The table below maps **design
intent**, not feature parity — many tools solve overlapping problems with
different trade-offs.

| | AI Native Gateway | LiteLLM | Portkey | LangSmith |
|---|---|---|---|---|
| **Core use case** | Enterprise governance & billing | Dev-friendly proxy | Observability + routing | LangChain debugging |
| **Session concept** | First-class (sticky + replay) | Per-request | Per-request | Trace-based |
| **Multi-tenancy** | Built-in (RLS on 90+ tables) | External wrapper | External | External |
| **Self-hosted** | ✅ 100% | ✅ Partial (Pro features cloud) | ❌ Cloud-first | ✅ |
| **Credential credibility** | Passive timing + probes | No | No | No |
| **MaaS billing** | ✅ Booster packs + invoicing | No | No | No |
| **Audit granularity** | Full system prompts + responses | Metadata only | Metadata + logs | Trace spans |

LiteLLM is excellent for dev-loop proxying; Portkey for SaaS observability;
LangSmith for debugging chains. AI Native Gateway targets **production
enterprises** that need RLS isolation, sticky sessions, cost attribution, and
full audit trails — not just request forwarding.

---

## Roadmap

See [ROADMAP.md](ROADMAP.md) for the full product roadmap. Key themes:

- **API Hub** (Q1 2026): auto-discovery, SpecBoost enrichment, asset center
- **Model Armor** (Q2 2026): adversarial prompt defense, PII detection & redaction
- **Advanced Governance** (Q3 2026): approval workflows, budget alerts, session archival policies

---

## 📚 Documentation

- [Architecture Diagram Collection](docs/architecture-diagrams.md) — full visual reference
- [Session Lifecycle](docs/session-lifecycle.md) — how sessions flow from first request to archival
- [MCP Gateway](docs/mcp-gateway/) — tool gateway design & usage
- [Operations & Pricing](docs/运营体系方案总结.md) — versioned pricing, booster packs, market intel (Chinese)
- [Deployment Guide](docs/deployment/local-deployment-guide.md) — k3s, Docker, systemd, health checks
- [Contributing Guide](CONTRIBUTING.md) — how to contribute code, docs, or translations
- **[Bootstrap Architecture](internal/bootstrap/README.md)** — new Stage-based startup flow (灰度验证中)
- **[Bootstrap Migration Report](docs/refactor/main-bootstrap-migration.md)** — Phase 1-3 完整总结

Internal design docs live in `docs/03-design/` — these are **working
documents** (CURRENT / SHADOW / PARALLEL grading) that reflect production
reality, not marketing material.

---

## 🔀 Dual-Repository Strategy

This project maintains **two parallel repositories**:

1. **Primary (codeup.aliyun.com)**: production deployment chain, full commit history, all branches
2. **Mirror (github.com)**: public community access, filtered history (no credentials/secrets)

Both repositories are **actively maintained** and accept contributions. The
GitHub mirror exists for community visibility and contributions from developers
who prefer GitHub workflows. The primary repository on codeup.aliyun.com is the
source of truth for production deployments.

Since 2026-10-08 the mirror's history is **filter-repo scrubbed** (known
secrets removed, deterministic hashes). Re-cloning from either repository is
safe; the scrubbed mirror remains a valid Git history. The sync process
(scripted in `scripts/sync/`) deterministically re-derives the scrubbed mirror
from local history: local dev proceeds normally, sync re-applies the filter and
force-pushes the sanitized tree.

---

## ✅ CI 与门禁（2026-09-14 起）

Multi-tenancy changes must pass the RLS gate (`make test-rls` — real PostgreSQL, requires `TEST_DATABASE_URL`) and the unit-test suite (`make test` — the same `go test ./...` CI runs via `verify.sh`).

### ursmcheck 隔离全量检查

在仓库根目录运行 `make guards-ursmcheck-isolated`。该目标先跑入口自测，再运行
`scripts/run-ursm-isolated.py`。它独立于 `guards-fast`、`guards-compile-gate` 和
`guards-ursmcheck`，无需提供数据库地址或凭据。

**首次准备**

- 使用完整 Git 克隆，有可解析的 `origin` 和 `origin/main`。浅克隆先执行
  `git fetch --unshallow origin`，缺主干引用时执行
  `git fetch origin +refs/heads/main:refs/remotes/origin/main`。
- 安装 GNU Make、Bash、Python 3.9+、与 go.mod 匹配的 Go（含 gofmt）、本机 Docker
  和 PostgreSQL 17 服务端、客户端及 `pg_stat_statements` 扩展。macOS 可用
  `brew install postgresql@17`。配置了 PGDG 软件源的 Debian/Ubuntu 可安装
  `postgresql-17 postgresql-client-17`。不需要启动常驻数据库。
- 本机 Docker 使用 Unix 套接字。先检查 `docker context inspect` 和 `docker info`，
  再执行 `docker pull postgres:17`。非标准安装路径可用
  `PG17_BIN=/path/to/pgsql/bin make guards-ursmcheck-isolated`。
- 检查 `git status --short`。实际测试对象为 HEAD 加暂存修改，忽略未跟踪文件。
  未暂存的受跟踪修改会阻断运行。请先审查差异，仅暂存打算验证的修改。

**执行与判定**

脚本在临时 Git 副本内运行更新器，使用专用 Go 缓存、仅监听私有 Unix 套接字的
PostgreSQL 17 和按 ID 绑定的禁网容器。它不继承外部数据库地址或 GOFLAGS。
脚本按 `go test -list` 枚举清单，先单跑编译门，再运行剩余测试，保留编译门内置
25 分钟预算。两组通过名单必须精确匹配，原 10 项必须存在。任一子测试跳过、
失败、缺项、包未完成或受跟踪文件被改写都会返回非零。成功末行包含
`0 skipped, 0 failed; cleanup complete`。正常退出、失败及可捕获的中断都会触发清理。
强制杀进程或断电后，先核对日志中临时目录的 cid 和 postmaster.pid，确认归属再清理。

**CI 与故障定位**

Codeup 的 `.workflow/main-verify.yml` 和 GitHub 的 `audit-guards-ci.yml` Linux
任务均先运行 `.workflow/prepare-ursm.sh` 再调用同一 Make 目标。准备脚本仅用于
一次性 CI 节点，补齐 Git 历史、主干引用和缺失镜像。Linux 节点需预装 PG17，或
已配置提供 PG17 的 apt 源并允许非交互安装。root 节点需有 postgres 系统用户及
runuser。节点还需可访问本机 Docker，允许创建禁网容器，并留足临时磁盘和运行时间。

| 失败提示 | 排查步骤 |
| --- | --- |
| PG17_BIN 或 pg_stat_statements | 核对 postgres、initdb、pg_ctl、psql 来自同一 17 版目录，检查扩展安装 |
| Docker / postgres:17 | 检查本机套接字权限及 `docker image inspect postgres:17`，不要切到远程 Docker |
| skip/fail、missing、package_pass=False | 看失败测试名和前面的 Go 输出，核对编译、超时及环境依赖 |
| Tracked files changed | 在独立工作树复核列出的登记册，确认漂移原因后再更新 |

---

## 🤝 Contributing

We welcome contributions! See [CONTRIBUTING.md](CONTRIBUTING.md) for:

- Code style & commit conventions
- How to run tests locally
- Submitting issues & pull requests

---

## 🔐 Security

Report security vulnerabilities to **security@kaixuan.dev** (not public issues).
We aim to respond within 48 hours.

---

## License

Licensed under the **Apache License 2.0**. See [LICENSE](LICENSE) for details.

---

## Acknowledgments

This project stands on the shoulders of:

- **Go** ecosystem: `pgx`, `go-redis`, `chi`, `otel`, `zap`
- **PostgreSQL** & **Redis** — rock-solid foundations
- **Vue 3** + **Element Plus** + **ECharts** — admin UI stack
- **OpenAI**, **Anthropic**, **Google** — protocol pioneers
- And the broader open-source AI infra community

---

## 最近更新

> **Historical update logs have been archived.** For detailed commit history, see `git log` or the [GitHub mirror](https://github.com/kaixuan/llm-gateway-go/commits/main).

### 2026-12-06（L381 轮 —— 共有死键清零）

- **i18n 技术债清理**：清除 55 个共有死键（`settings.billingWindowQuota.*` 37 键 + `systemConfig.billingWindowQuota.*` 17 键 + `common.piAnalysis.page.statPending` 1 键），修复 ja-JP/zh-CN 缺失的 `tabQueue` 键，所有 i18n 门全绿（shared-dead: 55→0, key-parity: PASS, cjk-count: 4443/4443）
- **改动面**：24 个语言包文件（8 语种 × 3 文件），净减 438 条翻译条目
- **验证读数**：零 schema 变更、零生产写、零部署

### 2026-12-04（文档一致性审计轮）

- **规模快照重钉**：Go 文件 7,814 → 7,879，test 文件 4,676 → 4,700，`sql/migrations/` SQL 1,394 → 1,398，`cmd/` 下包数 69 → 71（新增 `cmd/tools/model-costs`、`cmd/tools/unjudged-ledger`）
- **startup 迁移口径**：安装器内嵌 startup 迁移 434 → 440，编号序列当前到 1014

### 2026-11-28（24h 同步轮）

- **fix**（45 笔）：删除 session-analytics/v2/filter-options 重复注册（ServeMux 启动 panic）
- **feat**（16 笔）：探针侧按模型消解自适应协议
- **chore**（3 笔）：四位数迁移族 1000-1005 补台账自登记
- 合计 109 笔提交

### 2026-11-17（F3 残留地平线根修 + PI 错误分析系统）

- **F3 残留地平线三轮根修收口**：迁移 972 补 `model_offers_update_trigger` 丢 `unavailable_recover_at` 的根因，三条直写 cmb 恢复路径补齐触发器管不到的半边
- **PI 智能体错误自动分析系统 Phase 1 落地**：核心系统 + 管理页面（`PIAnalysisView.vue` 902 行）+ main.go 集成 + 并行车迁移 641 → 正典通道 971 收编
- **安全事件统一契约 + 出网 sink M2-2**：`internal/securityevent` 契约/severity/sink/memora 适配 + 576 行测试

### 2026-11-16（Phase 4 生产化 + plugin-architecture 合并）

- **Phase 4 生产化收口**：性能（Redis ID 映射缓存 / HTTP 连接池 / 批量导入导出）、安全（TOTP MFA + 备份码 / Redis 会话管理 / 令牌桶限流）、可观测（auth/tokens/users/MFA/sessions/rate-limit 指标 + Casdoor/DB/Redis 健康检查 + ring buffer 结构化日志）；新增依赖 `pquerna/otp`、`boombuler/barcode`，约 3,700 行生产代码 + 测试
- **plugin-architecture / Casdoor 审批落地合并**：双层审批架构（native L1 + Casdoor L2）——`internal/approval`（Router/Store/Providers）、`internal/casdoor`（webhook/审批客户端）

### 2026-11-15

- **注入检测验证遗留件落库**：LLM 判官引擎实现 + PII 模式扩展 + 验证套件编译收口
- **限流统一按 key 轮**：anomaly 观察模式/429 形状统一/TPM+并发+创建帽接线 + 日志脱敏假名化
- **routing_database_error 事故根修**：分类器三形态补齐 + 候选熔断 park 总预算收口

### 2026-11-11

- **被动时序特征采集断链修复**：三红根修（零值代理判据/时钟接缝/误导性报错层/Windows exec-bit 假红族）
- **上游恢复检测及时性改进**：建立 T0 观测锚点 + 可复采验收脚本
- **多层智能体系统**：意图识别 3 层架构（模块化 + 多层安全检测系统 Phase 1）

---

**更早的更新记录**已归档。完整提交历史请查看 `git log` 或访问 [GitHub 仓库](https://github.com/kaixuan/llm-gateway-go/commits/main)。

# Implementation Plan: Ollama Free-Model Discovery Integration

## Overview

Add Ollama as a built-in keyless provider preset in FreeDiscovery so an operator
can scan the local Ollama OpenAI-compatible `/v1/models` endpoint and import
locally hosted models into the existing OmniFree catalog flow.

## Architecture Decisions

- Reuse the existing `ProviderPreset` and `HTTPScanner` path instead of adding a
  second provider client or a new protocol.
- Keep the preset keyless and local-only by default. The SSRF-hardened scanner
  continues to require `LLM_GATEWAY_FD_PRIVATE_ALLOWLIST` for loopback or other
  private Ollama endpoints.
- Treat locally named models returned by a reachable Ollama instance as free,
  excluding documented `:cloud` and `-cloud` IDs. Use a shared host pool key
  and a zero cloud-quota fallback only for known local endpoint hosts while
  still honoring explicit exhausted or corrected quota state.
- Reject `ollama.com` and other public endpoints at scan time. Custom local
  hosts must be explicitly present in `LLM_GATEWAY_FD_PRIVATE_ALLOWLIST`.
- Do not change migrations, startup seed data, or production configuration in
  this slice. Add only the narrow OmniFree preflight policy needed to avoid
  inventing a cloud RPD limit for local Ollama candidates.

## Task List

### Phase 1: Provider preset

- [x] Add the Ollama preset metadata and local free/quota hooks.
- [x] Keep local quota preflight at zero fallback while honoring explicit
  exhaustion or corrected limits.
- [x] Add focused tests for preset registration, keyless request conversion,
  free-model filtering, cloud exclusion, pool/quota metadata, and local quota
  preflight behavior.

### Checkpoint: Provider preset

- [x] `go test ./domains/freediscovery/` passes.
- [x] `gofmt` and `git diff --check` pass.

### Phase 2: Documentation

- [x] Document the GitHub project choice, local endpoint, allowlist requirement,
  and discovery/import workflow.
- [x] Add the selected project and rejected alternatives to the change log.

### Checkpoint: Complete

- [x] Focused tests and build pass.
- [x] Task-stop audit passes before commit.
- [x] Changes are committed and pushed fast-forward to `main`.

## Risks and Mitigations

| Risk | Impact | Mitigation |
| --- | --- | --- |
| Local endpoints are blocked by SSRF protection | Discovery cannot reach Ollama | Require an explicit private allowlist and document it |
| Ollama model IDs are not priced | Paid/free classification could be wrong | The preset is explicitly keyless and local, with no upstream billing |
| Host capacity is shared across models | Quota accounting may overstate capacity | Assign all models to one host pool key and document that it is an estimate |

## Open Questions

- Whether a later deployment should seed a specific Ollama model. This slice
  leaves model selection to the operator because installed models vary by host.

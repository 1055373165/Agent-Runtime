<div align="center">

# Anvil (`Agent-Runtime`)

**A zero-dependency, production-grade autonomous software engineering runtime written in Go.**

[![Go Version](https://img.shields.io/badge/Go-1.23+-00ADD8?style=flat-square&logo=go)](go.mod)
[![External Deps](https://img.shields.io/badge/external%20deps-0-10B981?style=flat-square)](#architecture)
[![CI](https://img.shields.io/github/actions/workflow/status/1055373165/Agent-Runtime/ci.yml?branch=main&style=flat-square&label=CI)](.github/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg?style=flat-square)](LICENSE)

<br/>

<img src="docs/architecture.svg" alt="Anvil Autonomous Engineering Runtime Architecture" width="100%"/>

</div>

---

## Overview

**Anvil** turns autonomous coding agents from fragile prompt scripts into deterministic, crash-safe engineering infrastructure. Built strictly on the Go standard library (**0 external dependencies**), it enforces the **Inverted Trust Pyramid** (`Code > Verification > Prose`), **4-Layer Progressive-Disclosure Context Engineering**, and **Bounded-Context Multi-Agent Worktree Isolation**.

- **Hard Guarantees Over Prompt Prose**: Every change must clear AST-enforced architectural DAG & comment lint gates, deterministic verification bundles (`go vet`, `go test -race`, optional Playwright UI sidecar), and a **Zero-Bias Independent Reviewer** that never sees the builder scratchpad.
- **Crash-Safe & Secret-Safe by Default**: Atomic `fsync` + `rename` checkpoints, path-traversal-hardened run IDs, 16 MiB file/transcript safety bounds, normalized destructive-shell blocking, and automatic secret environment scrubbing (`*_API_KEY`, `*_TOKEN`, `*_SECRET`) for untrusted subprocesses.
- **Observable & Production-Ready**: Zero-dependency Prometheus `/metrics`, `/healthz`, `/readyz` server (`--metrics-addr`), live ANSI TUI dashboard, deterministic HTTP release fuzzing, blind self-eval suite, and multi-stage non-root Docker packaging.

---

## Key Features

### Autonomous Core Kernel
- **4-Layer Context Engine** ([`internal/contexteng`](internal/contexteng/compactor.go)): Byte-stable `L0` prefix for high KV-cache hit rates, `L1` mission state & tool offloading, `L2` micro-compaction preserving `ToolCallID` pairing, and **UTF-8 rune-boundary-safe** prefix/suffix slicing.
- **Dual SSE Streaming Providers** ([`internal/provider`](internal/provider/provider.go)): Native Anthropic Messages SSE & OpenAI-Compatible SSE adapters with pooled HTTP transports (`MaxIdleConns: 64`), `Retry-After` header parsing, ±20% jittered backoff, transient timeout retries, and Anthropic SSE `error` (`529`) frame recovery.
- **Sandboxed ACI Tool Runtime** ([`internal/aci`](internal/aci/registry.go), [`internal/sandbox`](internal/sandbox/executor.go)): Parallel read-only batching, atomic `fsync` file edits preserving POSIX permissions, 16 MiB read guard, whitespace-normalized shell blocking (`rm  -fr  /`), secret env scrubbing, and `exit 2` hard-blocking lifecycle hooks (`.anvil/hooks.json`).
- **Cognitive Closed-Loop Memory** ([`internal/memory`](internal/memory/local.go)): `Retain` / `Recall` / `Reflect` across 4 epistemic networks (`world`, `experience`, `observation`, `mental_model`) with an `mtime+size`-cached local JSONL backend using RRF hybrid ranking and automatic bounded `.anvil/MEMORY.md` compilation, plus an optional Hindsight HTTP adapter.

### Trust Pyramid & Multi-Agent Orchestration
- **Self-Enforced Policy-as-Code** ([`internal/policy`](internal/policy/archguard.go)): AST-verified unidirectional package dependency DAG (`RFC-001` / `RFC-002` / `RFC-003`) and zero-slop-comment lint checked on every `make check`.
- **Bounded-Context Worktree DAG** ([`internal/orchestrator`](internal/orchestrator/orchestrator.go)): Ephemeral read-only Explorer → Disjoint-ownership DAG Planner → Parallel `git worktree` workers enforced by sandbox `ScopedGate` → Typed Artifact Bus → Serialized Merge Coordinator with automated verification.
- **Crash-Safe Durable Store** ([`internal/store`](internal/store/runstore.go)): Path-validated `runID`, `fsync`-backed atomic checkpoints, step snapshot trajectory rewind (`anvil rewind`), 16 MiB-line `transcript.jsonl` replay, and monotonically protected `spec/features.json` ledger.

### Observability, Delivery & Evaluation
- **Zero-Dep Prometheus Telemetry** ([`internal/telemetry`](internal/telemetry/metrics.go)): Thread-safe atomic counters & latency histogram (`anvil_runs_total`, `anvil_llm_requests_total`, `anvil_llm_tokens_total`, `anvil_tool_calls_total`, `anvil_policy_checks_total`, `anvil_llm_latency_seconds`) served over `/metrics`, `/healthz`, and `/readyz`.
- **Vendor-Neutral Delivery & Evals** ([`internal/delivery`](internal/delivery/forge.go), [`internal/evals`](internal/evals/fuzzer.go), [`internal/tui`](internal/tui/dashboard.go)): `ForgeAdapter` (`generic`, `gitlab`, `gitea`, `github`, `webhook`), Canary SLO verification with rollback hook, seeded HTTP release fuzzer, blind eval runner, and zero-dep live ANSI TUI.

---

## Architecture

| Layer | Package | Responsibility |
| :--- | :--- | :--- |
| **Domain** | [`internal/domain`](internal/domain/types.go) | Core types, FSM phases, ledger invariants, memory & steering contracts (stdlib only) |
| **Durable Store** | [`internal/store`](internal/store/runstore.go) | Atomic `fsync` checkpoints, step rewind, 16 MiB JSONL transcripts, monotonic ledger |
| **Providers** | [`internal/provider`](internal/provider/provider.go) | Pooled Anthropic & OpenAI SSE streaming clients with `Retry-After` & jittered retry |
| **Context Engine** | [`internal/contexteng`](internal/contexteng/compactor.go) | `L0`–`L3` progressive disclosure, `AGENTS.md`/`SKILL.md`/`MEMORY.md`, UTF-8-safe offload |
| **Sandbox & ACI** | [`internal/sandbox`](internal/sandbox/executor.go), [`internal/aci`](internal/aci/registry.go) | Path-safe exec, secret scrubbing, `hooks.json`, `ScopedGate`, atomic tool suite |
| **Cognitive Memory** | [`internal/memory`](internal/memory/local.go) | `mtime`-cached RRF hybrid recall, reflection distillation, optional Hindsight adapter |
| **Policy & Verify** | [`internal/policy`](internal/policy/archguard.go), [`internal/verify`](internal/verify/factory.go) | AST DAG enforcement, zero-slop-comment lint, test/UI verification bundles |
| **Telemetry** | [`internal/telemetry`](internal/telemetry/metrics.go) | Zero-dependency Prometheus text exporter, `/healthz`, and `/readyz` server |
| **Harness & Orchestrator** | [`internal/harness`](internal/harness/engine.go), [`internal/orchestrator`](internal/orchestrator/orchestrator.go) | Single-agent inner loop, Zero-Bias Review, parallel worktree DAG & merge coordinator |
| **Delivery, Evals & TUI** | [`internal/delivery`](internal/delivery/forge.go), [`internal/evals`](internal/evals/fuzzer.go), [`internal/tui`](internal/tui/dashboard.go) | Vendor-neutral PR delivery, canary rollback, fuzzing, blind evals, live TUI |
| **CLI & Bench** | [`cmd/anvil`](cmd/anvil/main.go), [`cmd/anvil-bench`](cmd/anvil-bench/main.go) | Unified CLI binary (`v1.0.0`) and 5-suite production certification benchmarker |

<details>
<summary>Enforced Unidirectional Dependency DAG (Click to expand)</summary>

```text
cmd/anvil              -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, memory, telemetry, verify, gitops, harness, orchestrator, delivery, evals, tui}
internal/tui           -> internal/{domain, store, orchestrator}
internal/delivery      -> internal/{domain, sandbox, gitops, verify}
internal/evals         -> internal/{domain, store, provider, sandbox, verify}
internal/orchestrator  -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, memory, telemetry, verify, gitops, harness}
internal/harness       -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, memory, telemetry, verify, gitops}
internal/verify        -> internal/{domain, sandbox}
internal/aci           -> internal/{domain, sandbox, memory}
internal/gitops        -> internal/{domain, sandbox}
internal/memory        -> internal/{domain, provider}
internal/telemetry     -> internal/{domain}
internal/policy        -> internal/{domain}
internal/sandbox       -> internal/{domain}
internal/contexteng    -> internal/{domain}
internal/provider      -> internal/{domain}
internal/store         -> internal/{domain}
internal/domain        -> (Go stdlib only)
```

Full design specifications: [`docs/RFC-001-architecture.md`](docs/RFC-001-architecture.md), [`docs/RFC-002-multiagent.md`](docs/RFC-002-multiagent.md), [`docs/RFC-003-delivery-evals.md`](docs/RFC-003-delivery-evals.md).

</details>

---

## Quick Start

### 1. Verify Zero-Dependency Gates & Build

```bash
make deps-check   # confirms 0 external Go modules
make check        # go vet + self-enforced AST policy check + go test -race
make build        # compiles bin/anvil and bin/anvil-bench
make certify      # runs all 5 production benchmark certification suites
```

### 2. Run an Autonomous Engineering Task (with Telemetry)

```bash
export ANTHROPIC_API_KEY="sk-ant-..."
./bin/anvil run \
  --workspace /path/to/repo \
  --provider anthropic \
  --model claude-sonnet-4-20250514 \
  --metrics-addr 127.0.0.1:9090 \
  --goal "Add rate limiting middleware with unit tests and race verification"
```

OpenAI-compatible providers (`--provider openai --base-url ... --model ...`) and isolated worktree runs (`--worktree --push`) are supported out of the box.

### 3. Parallel Multi-Agent Worktree Orchestration

```bash
./bin/anvil orchestrate \
  --workspace /path/to/git-repo \
  --concurrency 3 \
  --provider anthropic \
  --model claude-sonnet-4-20250514 \
  --metrics-addr 127.0.0.1:9090 \
  --goal "Add cache and metrics packages in parallel, then wire them into HTTP middleware"
```

### 4. Crash Recovery, Memory, Delivery, Fuzzing, Evals & Live TUI

```bash
./bin/anvil inspect --run <run-id> --workspace .
./bin/anvil rewind --run <run-id> --step 3 --workspace .
./bin/anvil run --resume <run-id> --workspace .

./bin/anvil memory retain --network world --scope internal/billing --content "Amounts use integer cents"
./bin/anvil memory recall --query "integer cents" --scope internal/billing

./bin/anvil deliver --workspace . --forge gitlab --base main --canary-url https://canary.internal --dry-run=true
./bin/anvil fuzz --mode http --url http://127.0.0.1:8080 --routes /health,/api/v1/items --seed 42
./bin/anvil eval --suite docs/eval-suite.json --workspace .
./bin/anvil tui --run <run-id> --workspace .
```

### 5. Docker

```bash
make docker-build
docker run --rm -e ANTHROPIC_API_KEY -v "$PWD:/workspace" anvil:latest policy check --root /workspace
```

---

## Benchmarks & Production Certification

Measured on **Apple M3 Pro (12 cores)**, `darwin/arm64`, Go `1.23.3`. Full output in [`docs/benchmarks.md`](docs/benchmarks.md).

| Certification Suite | Headline Result | Gate | Status |
| :--- | :--- | :--- | :---: |
| **1. AST Policy-as-Code Gate** | **3,458 files/s** (`50.8 scans/s`, p50 `18.827ms`, `0` violations) | >= 2,000 files/s | PASS |
| **2. Dual SSE Streaming Providers** | **12,591 req/s** (`79ms`, p50 `1.521ms`, 429 `Retry-After` verified, `0` errors) | >= 1,000 req/s | PASS |
| **3. Context & Memory RRF Recall** | **592 queries/s** (1,000 entries, p50 `1.673ms`, UTF-8 valid, pairing preserved) | >= 500 queries/s | PASS |
| **4. Durable Store & Ledger** | `fsync` checkpoints **137.0 ops/s**, >128 KB reopen & path guard verified | 100% recovery | PASS |
| **5. E2E Harness & Worktree DAG** | Single-agent `2.227s` · 2-slice orchestration `1.164s` (`completed`) | All pass | PASS |
| **Blind Self-Eval Smoke Suite** | **3/3 passed**, mean score **100.0** | 100% pass | PASS |

---

## Development & Contributing

Contributions must uphold the repository engineering laws in [`AGENTS.md`](AGENTS.md):

1. Keep `go.mod` strictly zero external dependencies (`make deps-check`).
2. Respect the unidirectional DAG in [`internal/policy/archguard.go`](internal/policy/archguard.go).
3. Zero prose/TODO comments inside `internal/` and `cmd/` Go files (only `//go:` directives).
4. Ensure `make check`, `make certify`, and `golangci-lint` (`.golangci.yml`) pass cleanly before submitting a PR.

---

## License

Released under the [MIT License](LICENSE).

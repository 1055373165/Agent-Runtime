# Agent-Runtime

> **Production-grade, open-source Autonomous Software Engineering Runtime.**
> Built in zero-dependency Go around the **Inverted Trust Pyramid** (`Code > Verification > Prose`), **Policy-as-Code**, **Progressive-Disclosure Context Engineering**, and **Bounded-Context Ownership**.

[![Go Version](https://img.shields.io/badge/Go-1.23%2B-00ADD8?logo=go)](https://go.dev/)
[![Dependencies](https://img.shields.io/badge/external%20deps-0-brightgreen)](#architecture)

---

## Why Agent-Runtime?

Most AI coding agents fail in real engineering repositories because they rely on prompt prose instead of mechanical enforcement, pollute a single context window until quality collapses, or organize multi-agent teams by artificial job titles ("PM / Coder / QA") that amplify communication loss.

**Agent-Runtime** applies battle-tested production engineering principles:

1. **Inverted Trust Pyramid (`Code > Verification > Prose`)** — The agent never graduates a feature based on self-reported text. Every feature must pass AST-enforced Policy-as-Code gates, deterministic verification bundles (`go vet`, `go test -race`, optional Playwright UI CLI), and a **Zero-Bias Independent Reviewer**.
2. **Design First + Immutable Feature Ledger** — An Anthropic-style **Initializer** stage produces `spec/architecture.md` and a monotonically protected `spec/features.json` ledger before write tools are unlocked. Passing features cannot be silently deleted or regressed.
3. **4-Layer Progressive-Disclosure Context Engine** — Byte-stable `L0` System Prefix (for >90% Anthropic/OpenAI prompt cache hit rates), `L1` active mission state & tool-output offloading, `L2` micro-compaction preserving `ToolCallID` pairing, and `L3` structured summarization.
4. **Zero-Bias Independent Code Review** — Runs in a completely isolated LLM context containing **zero** builder scratchpad—only the approved spec, git diff, policy report, and verification bundle.
5. **Dogfooded Policy-as-Code** — `Agent-Runtime` enforces its own unidirectional package dependency DAG (`docs/RFC-001-architecture.md`) and zero-slop-comment rule on itself during every `make check`.
6. **Crash-Safe Durable Execution** — Atomic `checkpoint.json` snapshots + append-only `transcript.jsonl` event log enable seamless `agentrt run --resume <run-id>` recovery.

---

## Architecture (RFC-001 Enforced DAG)

```text
cmd/agentrt         -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, verify, gitops, harness}
internal/harness    -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, verify, gitops}
internal/verify     -> internal/{domain, sandbox}
internal/aci        -> internal/{domain, sandbox}
internal/gitops     -> internal/{domain, sandbox}
internal/policy     -> internal/{domain}
internal/sandbox    -> internal/{domain}
internal/contexteng -> internal/{domain}
internal/provider   -> internal/{domain}
internal/store      -> internal/{domain}
internal/domain     -> (Go stdlib only)
```

Read the full architecture specification in [`docs/RFC-001-architecture.md`](docs/RFC-001-architecture.md) and the L0 user-perspective map in [`docs/feature-map.json`](docs/feature-map.json).

---

## Quick Start

### 1. Verify Toolchain & Self-Enforced Policy Gates

```bash
make check
make build
```

`make check` runs:
- `go vet ./...`
- `go run ./cmd/agentrt policy check --root .` (verifies the RFC-001 package DAG and zero-slop-comment AST lint)
- `go test -race -count=1 ./...` (unit tests + full end-to-end inner-loop self-repair, Zero-Bias Review, GitOps atomic commit, and crash-resume tests)

### 2. Run an Autonomous Engineering Task

**Anthropic Messages API (with ephemeral prompt caching):**

```bash
export ANTHROPIC_API_KEY="sk-ant-..."
./bin/agentrt run \
  --workspace /path/to/repo \
  --provider anthropic \
  --model claude-sonnet-4-20250514 \
  --goal "Add rate limiting middleware with unit tests and race verification"
```

**OpenAI-Compatible API (OpenAI, DeepSeek, vLLM, OpenRouter, etc.):**

```bash
export OPENAI_API_KEY="sk-..."
./bin/agentrt run \
  --workspace /path/to/repo \
  --provider openai \
  --base-url https://api.openai.com/v1 \
  --model gpt-4.1 \
  --goal "Implement structured JSON logger with zero allocations on disabled levels"
```

### 3. Crash-Safe Resume & Run Inspection

```bash
./bin/agentrt inspect --run <run-id> --workspace /path/to/repo
./bin/agentrt run --resume <run-id> --workspace /path/to/repo
```

### 4. Standalone Policy Gate in CI

```bash
./bin/agentrt policy check --root .
./bin/agentrt policy check --root . --json
```

---

## Roadmap

- **Phase 1 (Implemented):** Zero-dependency Go Core Kernel, Dual SSE Streaming Adapters (Anthropic + OpenAI-compatible), Durable Checkpoint/Transcript Store, 4-Layer Progressive Context Engine, Sandboxed ACI Tool Runtime, AST Policy-as-Code Gates, Verification Factory + Playwright CLI Sidecar Contract (`tools/verify-ui`), Zero-Bias Independent Reviewer, GitOps Feature Branch & Atomic Commits, End-to-End Self-Repair & Resume Suite.
- **Phase 2:** Bounded-Context Multi-Agent Orchestrator (parallel `git worktree` workers partitioned strictly by bounded-context directory ownership, typed Artifact Bus, automated Merge/Rebase Conflict Resolver).
- **Phase 3:** Full Software Delivery Lifecycle (automated PR creation, Canary/Staging deployment verification, Release Fuzzing, Blind Sub-Agent Evals, and OTel/TUI observability dashboard).

# Anvil

> **Production-grade, open-source Autonomous Software Engineering Runtime.**
> Built in zero-dependency Go around the **Inverted Trust Pyramid** (`Code > Verification > Prose`), **Policy-as-Code**, **Progressive-Disclosure Context Engineering**, and **Bounded-Context Ownership**.

[![Go Version](https://img.shields.io/badge/Go-1.23%2B-00ADD8?logo=go)](https://go.dev/)
[![Dependencies](https://img.shields.io/badge/external%20deps-0-brightgreen)](#architecture)

---

## Why Anvil?

Most AI coding agents fail in real engineering repositories because they rely on prompt prose instead of mechanical enforcement, pollute a single context window until quality collapses, or organize multi-agent teams by artificial job titles ("PM / Coder / QA") that amplify communication loss.

**Anvil** applies battle-tested production engineering principles:

1. **Inverted Trust Pyramid (`Code > Verification > Prose`)** — The agent never graduates a feature based on self-reported text. Every feature must pass AST-enforced Policy-as-Code gates, deterministic verification bundles (`go vet`, `go test -race`, optional Playwright UI CLI), and a **Zero-Bias Independent Reviewer**.
2. **Design First + Immutable Feature Ledger** — An Anthropic-style **Initializer** stage produces `spec/architecture.md` and a monotonically protected `spec/features.json` ledger before write tools are unlocked. Passing features cannot be silently deleted or regressed.
3. **4-Layer Progressive-Disclosure Context Engine** — Byte-stable `L0` System Prefix (for >90% Anthropic/OpenAI prompt cache hit rates), `L1` active mission state & tool-output offloading, `L2` micro-compaction preserving `ToolCallID` pairing, and `L3` structured summarization.
4. **Zero-Bias Independent Code Review** — Runs in a completely isolated LLM context containing **zero** builder scratchpad—only the approved spec, git diff, policy report, and verification bundle.
5. **Dogfooded Policy-as-Code** — `Anvil` enforces its own unidirectional package dependency DAG (`docs/RFC-001-architecture.md`) and zero-slop-comment rule on itself during every `make check`.
6. **Crash-Safe Durable Execution** — Atomic `checkpoint.json` snapshots + append-only `transcript.jsonl` event log enable seamless `anvil run --resume <run-id>` recovery.

---

## Architecture (RFC-001 / RFC-002 / RFC-003 Enforced DAG)

```text
cmd/anvil              -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, memory, verify, gitops, harness, orchestrator, delivery, evals, tui}
internal/tui           -> internal/{domain, store, orchestrator}
internal/delivery      -> internal/{domain, sandbox, gitops, verify}
internal/evals         -> internal/{domain, store, provider, sandbox, verify}
internal/orchestrator  -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, memory, verify, gitops, harness}
internal/harness       -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, memory, verify, gitops}
internal/verify        -> internal/{domain, sandbox}
internal/aci           -> internal/{domain, sandbox, memory}
internal/gitops        -> internal/{domain, sandbox}
internal/memory        -> internal/{domain, provider}
internal/policy        -> internal/{domain}
internal/sandbox       -> internal/{domain}
internal/contexteng    -> internal/{domain}
internal/provider      -> internal/{domain}
internal/store         -> internal/{domain}
internal/domain        -> (Go stdlib only)
```

Read the full architecture specifications in [`docs/RFC-001-architecture.md`](docs/RFC-001-architecture.md), [`docs/RFC-002-multiagent.md`](docs/RFC-002-multiagent.md), and [`docs/RFC-003-delivery-evals.md`](docs/RFC-003-delivery-evals.md), plus the L0 user-perspective map in [`docs/feature-map.json`](docs/feature-map.json).

---

## Quick Start

### 1. Verify Toolchain & Self-Enforced Policy Gates

```bash
make check
make build
```

`make check` runs:
- `go vet ./...`
- `go run ./cmd/anvil policy check --root .` (verifies the RFC-001 package DAG and zero-slop-comment AST lint)
- `go test -race -count=1 ./...` (unit tests + full end-to-end inner-loop self-repair, Zero-Bias Review, GitOps atomic commit, and crash-resume tests)

### 2. Run an Autonomous Engineering Task

**Anthropic Messages API (with ephemeral prompt caching):**

```bash
export ANTHROPIC_API_KEY="sk-ant-..."
./bin/anvil run \
  --workspace /path/to/repo \
  --provider anthropic \
  --model claude-sonnet-4-20250514 \
  --goal "Add rate limiting middleware with unit tests and race verification"
```

**OpenAI-Compatible API (OpenAI, DeepSeek, vLLM, OpenRouter, etc.):**

```bash
export OPENAI_API_KEY="sk-..."
./bin/anvil run \
  --workspace /path/to/repo \
  --provider openai \
  --base-url https://api.openai.com/v1 \
  --model gpt-4.1 \
  --goal "Implement structured JSON logger with zero allocations on disabled levels"
```

### 3. Parallel Bounded-Context Multi-Agent Orchestration (Phase 2)

```bash
export ANTHROPIC_API_KEY="sk-ant-..."
./bin/anvil orchestrate \
  --workspace /path/to/git-repo \
  --concurrency 3 \
  --provider anthropic \
  --model claude-sonnet-4-20250514 \
  --goal "Add cache and metrics packages in parallel, then wire them into HTTP middleware"
```

How it works:
1. **Ephemeral Read-Only Explorer** (`RiskReadOnly` tools only) maps repository structure into a compact `CodebaseDigest` without polluting worker contexts.
2. **Bounded-Context Planner + Ownership Validator** splits the goal into an acyclic DAG of `ContextSlice`s and mechanically proves that concurrently executing slices own strictly disjoint paths.
3. **Isolated Git Worktrees + `ScopedGate`** execute parallel slices concurrently, blocking any cross-boundary file write at the sandbox tool layer.
4. **Typed Artifact Bus + Serialized Merge Coordinator** integrate completed slices via `git merge --no-ff` (with automated LLM conflict resolution and post-merge Policy + Test verification) and publish typed commit contracts to downstream waves.

### 4. Crash-Safe Resume, Step Rewind & Run Inspection

```bash
./bin/anvil inspect --run <run-id> --workspace /path/to/repo
./bin/anvil rewind --run <run-id> --list --workspace /path/to/repo
./bin/anvil rewind --run <run-id> --step 3 --workspace /path/to/repo
./bin/anvil run --resume <run-id> --workspace /path/to/repo
```

### 4.5 Declarative Steering: `AGENTS.md`, Bounded `MEMORY.md`, `SKILL.md`, and Lifecycle Hooks

- **Hierarchical Briefings**: Root `AGENTS.md` (or `CLAUDE.md`) loads into the byte-stable `L0` prefix; subdirectory `AGENTS.md` files are lazily disclosed once when a tool first enters that directory.
- **Bounded Auto-Memory**: `.anvil/MEMORY.md` is capped at 200 lines / 25KB to prevent context rot.
- **Progressive Skills**: Place playbooks under `.anvil/skills/<name>/SKILL.md` (with YAML `name`/`description` frontmatter). Only the index loads in `L0`; full bodies load on demand via `load_skill`.
- **Zero-Exception Lifecycle Hooks**: Configure `.anvil/hooks.json` (`pre_tool_use`, `post_tool_use`, `stop`); any hook returning **exit code `2`** deterministically blocks execution and feeds `stderr` back to the model.
- **Model-Tier Routing**: Pass `--fast-model` (Explorer/Reflector) and `--reviewer-model` (Zero-Bias Reviewer) alongside `--model` (Primary Builder).
- **Cognitive Closed-Loop Memory (`internal/memory`)**: Pluggable `Retain` / `Recall` / `Reflect` architecture with 4 epistemic networks (`world`, `experience`, `observation`, `mental_model`), zero-dependency local RRF hybrid recall + automatic `.anvil/MEMORY.md` compilation, `retain_memory` / `recall_memory` ACI tools, post-run failure reflection, and optional native HTTP adapter for enterprise Hindsight servers (`--memory-backend hindsight`).

```bash
./bin/anvil memory retain --network world --scope internal/billing --content "All monetary amounts use integer cents"
./bin/anvil memory recall --query "monetary cents" --scope internal/billing
./bin/anvil memory reflect --workspace .
```

### 5. Automated PR Delivery, Canary Verification, Release Fuzzing, Blind Evals & Live TUI (Phase 3)

```bash
# Vendor-neutral Change Request delivery (generic | gitlab | gitea | github | webhook)
# + live canary SLO verification + auto-rollback hook
./bin/anvil deliver \
  --workspace . \
  --forge gitlab \
  --forge-url https://gitlab.corp.internal \
  --base main \
  --canary-url https://canary.corp.internal \
  --canary-path /health \
  --rollback-cmd "./scripts/rollback.sh" \
  --dry-run=true

# Deterministic seeded HTTP Release Fuzzing (catches 5xx crashes with curl reproducers)
./bin/anvil fuzz --mode http --url http://127.0.0.1:8080 --routes /health,/api/v1/items --seed 42 --iterations 60

# Blind Sub-Agent Eval Suite (dogfooded on Anvil itself)
./bin/anvil eval --suite docs/eval-suite.json --workspace .

# Zero-Dependency Live ANSI Observability Dashboard
./bin/anvil tui --run <run-id> --workspace .
```

### 6. Standalone Policy Gate in CI

```bash
./bin/anvil policy check --root .
./bin/anvil policy check --root . --json
```

---

## Roadmap

- **Phase 1 (Implemented):** Zero-dependency Go Core Kernel, Dual SSE Streaming Adapters (Anthropic + OpenAI-compatible), Durable Checkpoint/Transcript Store, 4-Layer Progressive Context Engine, Sandboxed ACI Tool Runtime, AST Policy-as-Code Gates, Verification Factory + Playwright CLI Sidecar Contract (`tools/verify-ui`), Zero-Bias Independent Reviewer, GitOps Feature Branch & Atomic Commits, End-to-End Self-Repair & Resume Suite.
- **Phase 2 (Implemented):** Bounded-Context Multi-Agent Orchestrator (`internal/orchestrator`), Ephemeral Read-Only Explorer, Disjoint-Ownership DAG Planner & Validator, Hard Sandbox `ScopedGate` Write Isolation, Parallel `git worktree` Wave Scheduler, Typed Artifact Bus (`.anvil/runs/<id>/bus/artifacts.jsonl`), Serialized Merge Coordinator with LLM Conflict Resolver & Post-Merge Verification, and `anvil orchestrate` / enhanced `anvil inspect` CLI.
- **Phase 3 (Implemented):** Vendor-Neutral Change Request Delivery (`internal/delivery` `ForgeAdapter` supporting `generic`, self-hosted `gitlab`, `gitea`, `github`, and enterprise `webhook`), Canary Post-Deploy HTTP/UI SLO Verification with Automatic Rollback, Corpus-First Seeded Release Fuzzing & Blind Sub-Agent Eval Suite (`internal/evals`), Zero-Dependency Live ANSI Observability TUI (`internal/tui`), and `deliver` / `fuzz` / `eval` / `tui` CLI commands.
- **Phase 3.5 / v0.4.0 (Implemented):** Deterministic Lifecycle Hooks (`.anvil/hooks.json` `pre_tool_use`/`post_tool_use`/`stop` with `exit 2` hard-block), Progressive `SKILL.md` L0 Index + `load_skill` tool, Hierarchical `AGENTS.md`/`CLAUDE.md` Lazy Subdirectory Disclosure + 200-line/25KB Bounded `MEMORY.md`, Multi-Tier `ModelProfile` Routing (`--fast-model`, `--reviewer-model`), and Step Snapshot Trajectory Rewind (`anvil rewind`).
- **v0.5.0 (Implemented):** Pluggable Cognitive Memory Engine (`internal/memory`) absorbing Hindsight's `Retain`/`Recall`/`Reflect` & 4-network model (`local` zero-dep RRF + auto-compiled `.anvil/MEMORY.md`, plus optional native HTTP `hindsight` adapter), `retain_memory`/`recall_memory` ACI tools, post-run failure distillation, and `anvil memory` CLI.

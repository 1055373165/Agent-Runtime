# RFC-001: Anvil Core Architecture (Phase 1 Inner-Loop Foundation)

## 1. Mission & Design Thesis

`Anvil` is an open-source, production-grade **Autonomous Software Engineering Runtime**. It operationalizes three core engineering philosophies into executable Go infrastructure:

1. **Inverted Trust Pyramid (Code > Verification > Prose)**: Every recurring failure mode is converted into deterministic architecture boundaries, AST/Lint policy gates, and machine-verifiable runtime proofs before resorting to prose instructions.
2. **Progressive Disclosure Context Engineering**: Treat the LLM context window as scarce CPU L1 cache (`L0` stable index & Feature Map → `L1` structured spec & progress summaries → `L2` on-demand file slices), preserving byte-identical prefixes for maximum Prefix KV-Cache reuse.
3. **Bounded-Context Multi-Agent Isolation**: Never split agents by human job titles ("PM / Frontend / Backend"). Split exclusively by **context ownership** (vertical feature slices in isolated Git worktrees, ephemeral noise-isolating explorers, and zero-bias verification/review agents that never inherit builder scratchpads).

## 2. Enforceable Package Dependency DAG

Directory structure encodes architectural context. The following unidirectional import graph is **mechanically enforced** by `internal/policy/archguard.go` on every `make check`:

```text
cmd/anvil              -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, memory, telemetry, verify, gitops, harness, orchestrator, delivery, evals, tui}
internal/orchestrator  -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, memory, telemetry, verify, gitops, harness}
internal/harness       -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, memory, telemetry, verify, gitops}
internal/telemetry     -> internal/{domain}
internal/verify        -> internal/{domain, sandbox}
internal/aci           -> internal/{domain, sandbox, memory}
internal/gitops        -> internal/{domain, sandbox}
internal/memory        -> internal/{domain, provider}
internal/policy        -> internal/{domain}
internal/sandbox       -> internal/{domain}
internal/contexteng    -> internal/{domain}
internal/provider      -> internal/{domain}
internal/store         -> internal/{domain}
internal/domain        -> (ZERO internal imports; Go stdlib only)
```

Violating this DAG (e.g., `provider` importing `harness`, or `domain` importing `store`) fails `make check` immediately with an actionable root-cause remediation message.

## 3. Core Codebase Discipline (Dogfooded Self-Enforcement)

- **Zero Slop Comments**: `internal/policy/commentlint.go` inspects Go AST comment groups across `internal/` and `cmd/`. Only compiler directives (`//go:...`) are allowed; inline excuse/TODO/prose comments are rejected at build/check time so code remains self-explanatory and constraints live in types, tests, and linters.
- **Zero External Core Dependencies**: The Phase 1 Go kernel uses only the Go standard library for deterministic builds, minimal attack surface, and single-binary distribution.

## 4. Phase 1 Inner-Loop Execution State Machine

```text
Intake (Goal + Multimodal Artifacts)
  └─> Initializer (Design First -> spec/architecture.md + immutable spec/features.json + env/init.sh)
        └─> GitOps (Create isolated feature branch)
              └─> Incremental Executor Loop (1 atomic feature per cycle)
                    ├─> Progressive Context Builder (L0 stable prefix + L1 state + L2 on-demand)
                    ├─> Dual-Protocol Streaming LLM (Anthropic SSE / OpenAI-Compatible SSE)
                    ├─> Parallel ACI Tool Dispatch (Permission Gate -> OS Sandbox -> Output Offloading)
                    ├─> Policy-as-Code Gate (Arch DAG + Comment AST Lint + Language Linter)
                    ├─> Verification Factory (Unit/Regression + Playwright CLI Sidecar -> VerificationBundle)
                    └─> Zero-Bias Reviewer (Fresh Context: Spec + Diff + VerificationBundle only!)
                          ├─> Rejected -> Feedback injected as structured observation -> Fix cycle
                          └─> Approved -> Atomic Git Commit -> Mark feature passes=true -> Next feature / PR
```

## 5. Durable Persistence Layout (`.anvil/`)

All runtime state is externalized from the LLM context window into `.anvil/runs/<run-id>/`:

- `checkpoint.json`: Atomic rename-persisted state machine snapshot for crash-safe resumption.
- `transcript.jsonl`: Append-only structured event log (every turn, token/cache usage, tool call, latency, gate result).
- `features.json`: Structured acceptance ledger; executors may only transition `passes: false -> true`, never delete entries.
- `offload/`: Offloaded oversized tool outputs (> threshold) referenced by path + head/tail preview inside context.
- `artifacts/`: Verification bundles (test logs, Playwright screenshots/videos, statecharts, review verdicts).

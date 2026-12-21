# RFC-003: Full Software Delivery Lifecycle, Release Fuzzing, Blind Evals & Live TUI (Phase 3)

## 1. Mission

Close the loop from merged feature branch to production confidence under the **Inverted Trust Pyramid (`Code > Verification > Prose`)** with zero external Go dependencies:

1. **Vendor-Neutral Evidence-Backed Change Request Delivery (`internal/delivery/forge.go`, `pr.go`)**: Decouples SCM platforms behind a pure `ForgeAdapter` interface with zero-dependency native HTTP/Git adapters (`generic`, self-hosted `gitlab`, `gitea`/`forgejo`, `github`, and enterprise `webhook`). Generates Change Request payloads directly from Policy Reports, Verification Bundles, and Git diff stats with safe `--dry-run` artifact emission.
2. **Canary & Post-Deploy Verification (`internal/delivery/canary.go`)**: Executes multi-round live HTTP/SLO probes (status, body assertions, latency ceilings) and optional Playwright UI verification against deployed canary/staging URLs, automatically invoking a deterministic rollback hook on failure.
3. **Deterministic Release Fuzzing (`internal/evals/fuzzer.go`)**: Runs reproducible seeded adversarial HTTP/CLI mutation fuzzing (catching 5xx panics, boundary failures, malformed payloads with exact reproducers) alongside Go native `go test -fuzz` execution.
4. **Blind Sub-Agent Eval Suite (`internal/evals/blind.go`)**: Evaluates observable user-facing outcomes in a **strictly blind context** (zero builder prompts, commit notes, or scratchpads) combining deterministic assertions with an isolated LLM judge.
5. **Zero-Dependency Live Observability TUI (`internal/tui`)**: Pure-Go ANSI terminal dashboard rendering live phase, Prefix KV-Cache hit rate, feature/slice progress matrix, and Typed Artifact Bus stream for both single-context and multi-agent runs.

## 2. Updated Unidirectional Package Dependency DAG

```text
cmd/agentrt            -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, verify, gitops, harness, orchestrator, delivery, evals, tui}
internal/tui           -> internal/{domain, store, orchestrator}
internal/delivery      -> internal/{domain, sandbox, gitops, verify}
internal/evals         -> internal/{domain, store, provider, sandbox, verify}
internal/orchestrator  -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, verify, gitops, harness}
internal/harness       -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, verify, gitops}
internal/verify        -> internal/{domain, sandbox}
internal/aci           -> internal/{domain, sandbox}
internal/gitops        -> internal/{domain, sandbox}
internal/policy        -> internal/{domain}
internal/sandbox       -> internal/{domain}
internal/contexteng    -> internal/{domain}
internal/provider      -> internal/{domain}
internal/store         -> internal/{domain}
internal/domain        -> (Go stdlib only)
```

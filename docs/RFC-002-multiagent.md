# RFC-002: Bounded-Context Multi-Agent Orchestrator (Phase 2)

## 1. Core Thesis: Context Ownership Over Job Titles

Role-based multi-agent systems ("PM / Architect / Coder / QA") fail at scale because multiple agents mutate overlapping files while communicating through lossy prose.

`Agent-Runtime` Phase 2 splits work exclusively by **Bounded-Context Ownership**:

1. **Disjoint Write Scopes (`ContextSlice`)**: Every parallel worker owns an explicit, non-overlapping list of workspace paths (`OwnedPaths`). Two slices running concurrently are **mechanically forbidden** from owning overlapping paths.
2. **Hard Sandbox Enforcement (`sandbox.ScopedGate`)**: Each worker runs with a write-scope permission gate that rejects any `write_file` or `edit_file` call targeting a path outside its `OwnedPaths`.
3. **Physical Workspace Isolation (`git worktree`)**: Each runnable slice executes inside its own dedicated Git worktree branched from the integration branch HEAD, eliminating build-cache races and git index contention.
4. **Typed Artifact Bus (Zero Free-Form Gossip)**: Cross-slice coordination flows solely through immutable, append-only typed `ArtifactEnvelope` records (`contract`, `commit_proof`, `verification_bundle`, `conflict_resolution`) persisted under `.agentrt/runs/<run-id>/bus/artifacts.jsonl`.
5. **Ephemeral Noise-Isolating Explorer**: Deep read-only codebase reconnaissance executes in a throwaway read-only sub-context (`list_dir`, `read_file`, `grep_search` only) that emits a compact `CodebaseDigest` before planning.
6. **Serialized Integration Merge + Post-Merge Verification**: Completed slices merge into the run integration branch under a mutex (`git merge --no-ff`). On conflict, a dedicated Conflict Resolver reconciles markers and re-runs full Policy + Verification gates before advancing dependent waves.

## 2. Updated Unidirectional Package Dependency DAG

`internal/orchestrator` sits strictly above `internal/harness` with zero reverse dependencies:

```text
cmd/agentrt            -> internal/{domain, store, provider, contexteng, sandbox, aci, policy, verify, gitops, harness, orchestrator}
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

## 3. Execution Topology

```text
GoalInput
  ├─> [Optional] Ephemeral Read-Only Explorer (RiskReadOnly tools only)
  │       └─> CodebaseDigest artifact
  ├─> Bounded-Context Planner (Design First -> SlicePlan DAG)
  │       └─> Ownership Validator (acyclic DAG + disjoint OwnedPaths for concurrent slices)
  ├─> Integration Branch Setup (feat/agentrt-orch-<run-id>)
  └─> Parallel Wave / Ready-Queue Scheduler (bounded MaxConcurrency)
        ├── Worktree S1 (OwnedPaths: pkg/alpha) -> Phase 1 Harness + ScopedGate -> Policy + Verify + Zero-Bias Review
        ├── Worktree S2 (OwnedPaths: pkg/beta)  -> Phase 1 Harness + ScopedGate -> Policy + Verify + Zero-Bias Review
        └── Serialized Merge Coordinator
              ├─> git merge --no-ff -> [on conflict: LLM Conflict Resolver + marker check]
              ├─> Post-Merge Policy + Verification Gate on Integration Tree
              ├─> Publish Typed ArtifactEnvelope -> Typed Artifact Bus
              └─> Unlock dependent slices (e.g., S3 depends on [S1, S2]) with upstream contracts
```

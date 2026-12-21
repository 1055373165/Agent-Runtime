# Benchmarks & Certification

All benchmarks were executed on **Apple M3 Pro (12 cores)**, `darwin/arm64`, Go `go1.23.3`, using zero external dependencies via [`cmd/anvil-bench/main.go`](../cmd/anvil-bench/main.go) and standard Go benchmarks (`go test -bench`).

To reproduce locally:

```bash
make deps-check
make build
make bench
make certify
./bin/anvil eval --suite docs/eval-suite.json --workspace .
```

---

## Summary Certification Gates

| Suite | Workload | Measured Result | Gate | Status |
| :--- | :--- | :--- | :--- | :---: |
| **Suite 1 — AST Policy Gate** | 200 full scans over repository (68 files/scan, 13,600 files total) | **3,458 files/s** (`50.8 scans/s`, p50 `18.827ms`, p99 `35.271ms`, `0` violations) | >= 2,000 files/s & 0 violations | PASS |
| **Suite 2 — Dual SSE Providers** | Loopback TCP, 32 concurrency, 1,000 Anthropic + OpenAI streams + 429 `Retry-After` probe | **12,591 req/s** (`79ms`, p50 `1.521ms`, p99 `12.803ms`, `0` errors) | >= 1,000 req/s & 0 errors | PASS |
| **Suite 3 — Context & Memory RRF** | 200-turn UTF-8 history compaction + 1,000 `LocalBackend.Recall` queries over 1,000 entries | **592 queries/s** (`1.69s`, p50 `1.673ms`, p99 `2.068ms`, UTF-8 valid, pairing preserved) | >= 500 queries/s & UTF-8 valid | PASS |
| **Suite 4 — Durable Store & Ledger** | 20 atomic `fsync` checkpoints + >128 KB transcript reopen + rewind + regression block | **137.0 ops/s** (`146ms`), path traversal guard & regression block verified | 100% recovery & guard pass | PASS |
| **Suite 5 — E2E & Worktree DAG** | Full single-agent Harness + parallel 2-slice Worktree Orchestrator + Prometheus export | Single-agent `2.227s` (`completed`); 2-slice orchestration `1.164s` (`completed`) | `completed` & telemetry pass | PASS |
| **Blind Self-Eval Suite** | [`docs/eval-suite.json`](eval-suite.json) (`EVAL-01`, `EVAL-02`, `EVAL-03`) | **3/3 passed**, mean score **100.0** | 100% pass | PASS |

---

## Microbenchmarks (`go test -bench`)

Executed with `make bench`:

```text
goos: darwin
goarch: arm64
cpu: Apple M3 Pro

BenchmarkPolicyCheckSelf-12               63   50829630 ns/op   7239821 B/op   176266 allocs/op
BenchmarkParseAnthropicSSE-12         120198       9892 ns/op     70081 B/op       95 allocs/op
BenchmarkParseOpenAISSE-12            157306       7676 ns/op     68929 B/op       70 allocs/op
BenchmarkMicroCompactAndOffload-12    164193       7215 ns/op     23976 B/op      192 allocs/op
BenchmarkExecuteBatchReadOnly-12        6735     177709 ns/op    122328 B/op      619 allocs/op
BenchmarkLocalMemoryRecall1000-12        697    1585662 ns/op   2150806 B/op    27194 allocs/op
BenchmarkRunStoreCheckpointAndAppend-12  139    8513134 ns/op      4783 B/op       40 allocs/op
```

> `BenchmarkRunStoreCheckpointAndAppend` includes real POSIX `fsync` before atomic `rename` on every checkpoint snapshot, prioritizing crash durability over raw buffered write speed.
> `BenchmarkLocalMemoryRecall1000` evaluates four-signal RRF fusion (`keyword`, `scope/entity`, `recency`, `confidence`) over an `mtime+size`-validated in-memory cache without re-parsing `entries.jsonl`.

---

## Detailed Certification Output (`make certify`)

### Suite 1: AST Policy-as-Code Gate
- Total Files Checked: `13600` (`68` files/scan)
- Throughput: `3458 files/s` (`50.8 scans/s`)
- Latency (p50 / p99): `18.827ms` / `35.271ms`
- Violations: `0`

### Suite 2: Dual SSE Streaming Providers (Loopback TCP, 32 Concurrency, 1,000 Requests)
- Throughput: `12591 req/s` (`1000` reqs in `79ms`)
- Latency (p50 / p99): `1.521ms` / `12.803ms`
- Retry-After 429 Recovery: `Verified`
- Errors: `0`

### Suite 3: Context Engineering & Cognitive Memory RRF Recall
- Micro-Compacted Results: `96` (UTF-8 Valid: `true`, Pairing Preserved: `true`)
- RRF Recall Throughput (1,000 entries): `592 queries/s` (`1.69s` total)
- RRF Recall Latency (p50 / p99): `1.673ms` / `2.068ms`

### Suite 4: Crash-Safe Durable Store & Monotonic Ledger
- Atomic fsync Checkpoints: `20` saved in `146ms` (`137.0 ops/s`)
- Path Traversal Guard: `Verified`
- Large (>128KB) Transcript Reopen: `Verified`
- Step Rewind (`step=5`) & Regression Block: `Verified`

### Suite 5: End-to-End Harness & Parallel Multi-Agent Worktree Orchestration
- Single-Agent Harness (`Init → Tool → Policy → Verify → Review → Commit → Resume`): `2.227s` (`completed`)
- Multi-Agent 2-Slice Worktree Orchestration (`ScopedGate` + Merge): `1.164s` (`completed`)
- Zero-Dep Prometheus Telemetry Export: `Verified`

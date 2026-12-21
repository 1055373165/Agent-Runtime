# AGENTS.md — Agent-Runtime Engineering Briefing

## Commands (Single Source of Truth)
- Full verification gate (MUST pass before claiming done): `make check`
- Build native binary: `make build`
- Standalone AST policy check: `go run ./cmd/agentrt policy check --root .`
- Blind self-eval smoke suite: `./bin/agentrt eval --suite docs/eval-suite.json --workspace .`

## Non-Negotiable Architecture & Code Laws
1. **Zero External Dependencies**: Core Go modules in `go.mod` must stay standard library only (`go list -m all` contains only the root module).
2. **Enforced Unidirectional DAG**: Respect `internal/policy/archguard.go` and `docs/RFC-001` / `RFC-002` / `RFC-003`. Register any new top-level `internal/` package before importing it.
3. **Zero Slop Comments**: Never write explanatory, TODO, or excuse comments inside `.go` files under `internal/` or `cmd/` (only `//go:` compiler directives are permitted).
4. **Vendor-Neutral SCM**: Never hardcode GitHub/GitLab CLIs inside core packages; route through `internal/delivery.ForgeAdapter`.
5. **Definition of Done**: A change is complete only when `make check` (`go vet`, `policy check`, `go test -race -count=1 ./...`) exits `0`.

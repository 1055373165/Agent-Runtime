# `verify-ui` Deterministic UI Verification CLI

Language-agnostic Playwright sidecar invoked by `internal/verify` (`Factory.UIVerifyScript`) to produce machine-verifiable UI artifacts (screenshots, console error checks, failed network asset checks) without bloating LLM context or coupling browser tooling into the Go core kernel.

## Contract

```bash
node tools/verify-ui/verify-ui.mjs \
  --url http://127.0.0.1:3000 \
  --out-dir .agentrt/runs/<run-id>/artifacts
```

Outputs a single JSON object on `stdout` conforming to `domain.VerificationCheck`:

```json
{
  "name": "playwright-ui",
  "kind": "ui",
  "passed": true,
  "duration_ms": 1420,
  "summary": "Verified http://127.0.0.1:3000 (HTTP 200, 0 console errors, 0 failed assets)",
  "artifacts": ["/abs/path/to/ui-verification.png"]
}
```

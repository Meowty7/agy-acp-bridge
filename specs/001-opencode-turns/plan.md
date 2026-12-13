# Implementation plan: OpenCode turn handling

**Feature:** [001-opencode-turns](spec.md)

**Goal:** Distinguish auxiliary requests and failed turns without guessing from
assistant text or replaying an ACP turn that agy already retried.

**Architecture:** An opt-in OpenCode hook sends `X-Agy-Request-Kind` and
`X-Agy-Structured-Errors: 1` on the configured provider only. Go owns ACP
session state and error classification. A client without the hooks retains
the existing contract. No change to authentication or the model protocol.

**Stack:** Go 1.27, Node test runner, OpenCode V2 session hooks.

### 1. Bridge

1. Add failing fake-ACP HTTP tests under `cmd/agy-acp-bridge` for explicit
   compaction, a primary request resembling a summary, auxiliary isolation,
   and a provider failure with sensitive detail. Run the focused Go tests.
2. In `main.go`, accept a single known kind. `primary` overrides prompt
   heuristics, `compaction` is a tool-free uncommitted summary, and `title`
   and `generate` run independently of the main conversation. Missing,
   ambiguous or unknown values use the existing fallback.
3. In `sink.go` and `acp.go`, opt-in terminal failures emit one sanitized
   `error` event with numeric code followed by `[DONE]`, or a matching HTTP
   error for non-streaming clients. No fabricated assistant answer. Preserve
   recovered answers. Cancel recognized authorization failures immediately;
   bound other retries. Never log the API error detail. OpenCode 2.5.1's
   `session.generate` bypasses the session retry hook and resends 429/502
   errors. For these two errors on structured `generate` streams only, send
   424 (failed dependency) with the original code in `error.bridge_code`.
   Avoid “rate limit” in the 424 message: OpenCode matches that text even
   when the status is not retryable.
4. For opted-in ACP requests, distinguish reported consumption from context
   occupancy and count API failures once per turn in a content-free log.
   Verify normal, recovered and failed paths; run `go test ./...`.

### 2. OpenCode

1. Write failing Node tests for scoped headers, retry policy and a manually
   configured provider. Run `node --test opencode/test/*.test.js`.
2. Add `options.turnHandling: true` to `opencode/plugin/index.mjs`. Register
   the hooks even when the provider already exists. Support `hooksOnly: true`
   to skip discovery and startup when manual providers load after setup.
   Suppress retries of terminal bridge errors, leaving unrelated transport
   failures alone.
3. Verify defaults and the opt-in path. Document installation with a manual
   provider and the standalone HTTP contract in `docs/configuration.md`.

### 3. Integration gate

Review the diff, run Go race tests and the Node suite. Build before running
an isolated OpenCode lab against a synthetic ACP process on port 8799 with
its own session file. Verify request counts, terminal state and log redaction.
No deployment or publication in this pass.

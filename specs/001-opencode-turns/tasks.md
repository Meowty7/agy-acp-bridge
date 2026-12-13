# Tasks: OpenCode turn handling

## Bridge

- [x] T001 [US1] Reproduce terminal and recovered API failures with the fake ACP backend in `cmd/agy-acp-bridge/`.
- [x] T002 [US1] Propagate sanitized errors and bound retries in `cmd/agy-acp-bridge/{acp,sink}.go`.
- [x] T003 [US2] Test explicit request kinds, legacy detection and pending calls in `cmd/agy-acp-bridge/`.
- [x] T004 [US2] Route auxiliary requests without consuming the main turn in `cmd/agy-acp-bridge/main.go`.
- [x] T005 [US3] Test and log context, reported usage and failure counts in `cmd/agy-acp-bridge/acp.go`.

## OpenCode

- [x] T006 [US1] Test provider scoping, opt-in, manual registration and retry decisions in `opencode/test/`.
- [x] T007 [US2] Implement request and retry hooks in `opencode/plugin/` and run the plugin tests in `.github/workflows/ci.yml`.
- [x] T008 [US3] Document opt-in, fallback, errors and metrics in `docs/configuration.md`.

## Verification

- [x] T009 Review the combined diff and run static checks, the Go race suite and Node tests.
- [x] T010 Exercise the configured plugin and bridge against simulated ACP in an isolated OpenCode instance.

OpenCode 2.5.1, isolated on port 8799 with synthetic ACP: 10/10 cases passed.
The fragmented 403 produced one prompt, one cancellation and one failed step.
Persistent 429 produced three reported attempts in one turn. A recovered 429
produced an answer with one counted failure. Manual and managed provider paths,
legacy output, text, tool round-trip, and `generate` 429/502 also passed.

Live ACP smoke test: Hydrogen Low returned the expected text twice. The
second turn sent only the new message (`send=1/3`) and reported 2,188 input
tokens and 6,456 cached tokens. With the manual provider and hooks enabled,
Neon Low made one OpenCode read call and returned the exact fixture contents.
All three turns reported zero failures. This checks cache reuse, not quota
savings relative to an earlier build.

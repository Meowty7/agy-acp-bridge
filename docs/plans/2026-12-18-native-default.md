# OpenCode native default implementation plan

**Goal:** Make native ACP the default in v0.5.0 and preserve read metrics across compaction.

**Architecture:** Resolve the transport in plugin setup. Keep the standalone server and manual HTTP provider independent. Save per-session counter deltas before compaction or teardown without disturbing the pending tool.

**Tech stack:** OpenCode V2, LanguageModelV3, Node.js, Go and GitHub Actions.

### 1. Transport selection

1. In `opencode/test/plugin-turn-handling.test.js`, cover a bare entry, explicit modes and existing HTTP options. Run `node --test opencode/test/plugin-turn-handling.test.js` and verify the missing default.
2. Change `opencode/plugin/index.mjs` to honor explicit `native` first and preserve port, token file and HTTP hook configurations. Run the same tests and verify no HTTP request on the default path.

### 2. Live read metrics

1. In `opencode/test/native.test.js`, interrupt a sequence of reads with a summary. Check the cache before the last result arrives. Verify that `node --test --test-name-pattern='read metrics' opencode/test/native.test.js` fails on missing counters.
2. Update `opencode/plugin/native/{index,prompt,reads}.mjs` to checkpoint the matching primary session, preserving its index. Test repeated summaries, unrelated sessions, continuation, replacement and cleanup in both modes. Run `npm --prefix opencode test`.

### 3. Compatibility and release

1. Update `README.md`, `README.es.md`, `docs/configuration.md`, `docs/how-it-works.md`, `opencode/README.md` and `opencode/package.json`. Document `native: false` for HTTP and the `^0.4.0` rollback.
2. Check `scripts/release-assets.sh` and `.github/workflows/release.yml`. Run `go vet ./...`, `go test -race ./...`, build the release assets and test the packaged plugin in isolated OpenCode profiles.
3. Verify CI on the published commit before tagging. Check the draft's artifacts, checksums and provenance before publication.

# Native live read deduplication implementation plan

**Goal:** Measure or shorten repeated `read` results on the way to ACP while OpenCode executes every call and retains every original result.

**Architecture:** Share the numbered-line parser and range formatting with summary compaction. Track only recent line fingerprints within one primary prompt. Compare after tool validation, before returning the MCP result. Discard the index when the prompt ends or context continuity is uncertain.

**Tech Stack:** Node built-ins, LanguageModelV3, MCP, ACP.

---

1. Add failing cases to `opencode/test/native-reads.test.js`, `native.test.js` and `fakes/native-agy.mjs`. Run `node --test --test-name-pattern='live read' opencode/test/native*.test.js` and verify missing behavior.
2. Implement bounded tracking in `opencode/plugin/native/reads.mjs`. Share parsing with `prompt.mjs`. Cover partial overlaps, edits, full rereads, expiration, capacity, media, errors and unknown formats.
3. Wire `nativeReadDedup` through `opencode/plugin/index.mjs` and `native/index.mjs`. Keep the default `off` and report potential and actual savings separately. Verify isolation and unchanged messages in the fake ACP round trip.
4. Run `npm --prefix opencode test`, `git diff --check` and a package dry run. Verify both modes in isolated real low-effort sessions using synthetic data.
5. Document the modes and limits in `docs/configuration.md`. Back up local configuration and activate `observe` when idle. Check plugin status and diagnostics without logging tool text, paths or identifiers.

# Native ACP stream and history implementation plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Preserve response fragments and tool results across retries and slow tools, and avoid expanding binary attachments during history checks.

**Architecture:** `Session` owns the ACP prompt across OpenCode steps. Keep queued calls under its existing history and tool checks after releasing MCP, and use one cancellation per ACP prompt. Normalize binary data only for the history fingerprint.

**Tech Stack:** Node.js, `node:test`, LanguageModelV3, ACP and MCP.

---

### 1. Stream boundaries

1. Extend `opencode/test/fakes/native-agy.mjs` and `opencode/test/native.test.js` with split terminal errors, retry recovery into text and tools, and interleaved output.
2. Run `node --test opencode/test/native.test.js` and confirm the incorrect status or missing output in each case.
3. In `opencode/plugin/native/index.mjs`, separate retry notices from terminal errors. Hold ordered deltas until the next tool result passes validation.
4. Repeat the tests and check quota, cancellations and ordinary warnings.

### 2. Deferred tools

1. Simulate concurrent reads with a shortened deadline. Assert both results arrive in order in one continuation, revoked calls stay unavailable and interruption cancels once.
2. Reproduce the missing second call and duplicate cancellation with the native suite.
3. Keep outstanding calls in `opencode/plugin/native/index.mjs` through deferral and coordinate cancellation with `opencode/plugin/native/acp.mjs`.
4. Check `docs/configuration.md` against the tested behavior.

### 3. History and verification

1. Add checks for binary fingerprints, JSON arguments and null results in `opencode/test/native-reads.test.js`. Run `node --test opencode/test/native-reads.test.js` before and after changing `opencode/plugin/native/prompt.mjs`.
2. Measure a synthetic 1 MiB attachment and verify changed bytes still invalidate history.
3. Run `npm --prefix opencode test` and `git diff --check`. Keep deployment and publication separate.

# Native large results and recovery implementation plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Give the model every tool result in full, continue a turn after its process is lost, and measure the effect on quota.

**Architecture:** `Session` already pauses an ACP prompt for slow tools and returns their results in a new one. Reuse that path for results `agy` would hide. When no process holds a pending call, start another one from the history OpenCode supplies.

**Tech Stack:** Node.js, `node:test`, LanguageModelV3, ACP and MCP.

---

## Measurements

Taken with `agy` 1.6.3, Gemini Helium Low and synthetic prompts.

- `agy` shows up to 10,240 UTF-8 bytes of a tool result, added up across text blocks. One byte more and the model gets a file path. Images follow the same limit by file size.
- In 31 recorded sessions, 498 of 3,532 results were over the limit. The model spent 148 of 1,591 calls only on reading them again in pieces.
- Replaying those sessions with every result visible takes 1,469 calls, but processes about 9% more context, because full results stay in it. This assumes the model makes the same calls otherwise. The benefit is complete results, not lower quota.
- With 90,000 tokens of context, a call after a large result read 90,131 tokens from the cache and sent 10,595 new ones, mostly the result.
- `agy` confirms `session/cancel` within 4 ms without waiting for its MCP call. If the MCP answer arrives first, it starts the next parallel call, which a pausing session refuses.
- Each nonzero `usage_update` is one model call. Their sum matches the total `agy` reports for the prompt.
- Replaying 200 recorded turns with at most two or three idle processes caused no extra reloads. A limit of one caused four.

### 1. Large results

1. Extend `opencode/test/fakes/native-agy.mjs` and `opencode/test/native.test.js` with text over the limit, images, parallel calls and a cancellation `agy` never confirms.
2. In `opencode/plugin/native/index.mjs`, pause the prompt when a result exceeds 10,000 bytes. Answer MCP only after the cancellation is confirmed, or after one second.
3. Accept parallel calls that arrive during the pause.

### 2. Recovery

1. Assert that a result continues the task after a plugin reload or an expired wait, and that used or interrupted results still return `409`.
2. Remember the last used or discarded call of each conversation. Treat any other result without a process as history.
3. Report a missing sign-in as `401` from `opencode/plugin/native/acp.mjs`.

### 3. Processes and leftovers

1. Close the process of a deleted conversation. Above three idle processes, close the one with the smallest context.
2. Remove private directories older than a week. Refresh those of live sessions once a day.

### 4. Metrics and models

1. Write one line per turn with model calls, tokens, large results and rebuilds, also without live reads.
2. Add Gemini Helium to the plugin and the Go catalog.
3. Run `node --test opencode/test/*.test.js`, `go test ./...` and `git diff --check`. Keep deployment and publication separate.

# Native read overlap implementation plan

**Goal:** Reduce repeated file text in native summaries while keeping every live OpenCode tool call and result intact.

**Architecture:** Enable the change with `nativeCompactReads: true`. Give the primary agent guidance for targeted reads. Match numbered lines only within the history of a single explicit compaction, before ACP splits it into 180,000-byte prompts. Leave HTTP, history digests, permissions and model selection unchanged.

**Tech Stack:** OpenCode V2, LanguageModelV3, Node built-ins, ACP.

---

### 1. Capture the regression

- Test overlapping `read` ranges and the number of ACP prompts in `opencode/test/native.test.js`. Check unrelated paths, edited files, disabled mode and auxiliary generation.
- Test line matching, preservation of unrecognized output and aggregate counters in `opencode/test/native-reads.test.js`. Run `node --test opencode/test/native-reads.test.js opencode/test/native.test.js` and confirm the overlapping fixture still takes two prompts.

### 2. Reduce the summary input

- Wire the option through `opencode/plugin/index.mjs` and `opencode/plugin/native/index.mjs`. In `opencode/plugin/native/prompt.mjs`, retain the request kind and process verified text before chunking. Keep original inputs and results for live tools.
- Use exact path, line number and text. Preserve changes, errors, media and metadata. Replace repeated ranges only when a reference saves bytes. Report aggregate counts without file names, session identifiers or text.
- Run `npm --prefix opencode test` and `git diff --check`. Expect a single prompt for the overlapping fixture, two for the controls.

### 3. Validate in isolation

- Test targeted reading with Neon Low and summary generation with Hydrogen Low using synthetic files. Verify OpenCode's `agents.compaction.model` and the primary model separately.
- Document the opt-in, metrics and rollback in `docs/configuration.md`. Keep the live installation and public defaults unchanged.

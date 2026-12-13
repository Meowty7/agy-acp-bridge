# Native ACP provider implementation plan

**Goal:** Run an opt-in OpenCode `LanguageModelV3` directly against the official `agy acp` CLI without an HTTP listener, OpenAI chat translation or Go binary.

**Architecture:** A scoped OpenCode plugin owns the SDK, stream lifetimes and ACP processes. The agent receives OpenCode's system instructions via ACP metadata. A private per-session IPC relay forwards MCP requests to OpenCode as native tool calls; only the matching continuation can return results.

**Tech Stack:** Node built-ins, OpenCode V2, AI SDK v3 protocol, ACP JSON-RPC, MCP stdio.

---

### 1. Local tool transport

- Add `opencode/test/native-mcp.test.js` covering tool discovery, round trip, isolation, rejection and disposal. Run `node --test opencode/test/native-mcp.test.js` before implementing.
- Implement `opencode/plugin/native/mcp.mjs` and `relay.mjs`. Use a private pipe, one ephemeral capability, no network listener. Exercise the real relay process in the test.

### 2. Native model

- Add `opencode/test/native.test.js` using a synthetic ACP subprocess. Run `node --test opencode/test/native.test.js` to reproduce the missing provider.
- Implement `opencode/plugin/native/` with `session/new`, model selection, system append, content blocks, usage, tool continuation, cancellation, isolated auxiliary turns and sanitized errors. Test abort during startup, streaming and tool use. Verify `doGenerate` uses the same path.

### 3. OpenCode integration

- Test scoped registration in `opencode/test/` before changing `opencode/plugin/index.mjs`. Register a separate native provider on explicit opt-in and dispose it with the plugin. Preserve HTTP mode.
- Run `node --test opencode/test/*.test.js`, `git diff --check` and an isolated OpenCode test with no bridge. Check actual model selection, a read tool, follow-up, interruption and errors. Use only synthetic inputs and content-free diagnostics. Validate with low-effort real ACP before local adoption.
- Document configuration and rollback in `docs/configuration.md`. Review the diff and commit only the covered changes.

### Acceptance checks

- In a disposable OpenCode profile, list models before sending a prompt: this must not launch `agy`. Check the eight native entries alongside the manual HTTP catalog.
- In one long-lived OpenCode server, send a message, a follow-up, a read of a synthetic file and another follow-up. Confirm one ACP initialization, four prompts and a single tool result. An auxiliary generation must have a separate tool-free session.
- Interrupt both an active stream and a pending OpenCode tool. Each interruption must send one ACP cancellation. Check that an expired result cannot resume the session and that shutdown removes the private socket, temporary workspace and owned MCP schemas.
- With the authenticated CLI, check a two-turn synthetic recall on Hydrogen Low and a single OpenCode read on Neon Low. Record token counts and event types only.

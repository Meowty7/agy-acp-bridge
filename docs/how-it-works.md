# How it works

## Native OpenCode provider

The [default native provider](configuration.md#native-opencode-provider) implements
`LanguageModelV3` and talks to the official `agy acp` process over stdio. Each active
conversation owns a process. OpenCode's system instructions go in
`_meta.antigravity.systemPrompt.append` when the ACP session opens.

One ACP prompt can span several OpenCode steps. A private MCP relay waits while
OpenCode checks permissions and runs a tool. `agy` starts the relay with the Bun runtime
embedded in OpenCode, or with Node.js when OpenCode's executable cannot run it. The next
step supplies the matching result to that same prompt. A summary runs in the same ACP
session, so it reads the conversation from the cache. Context usage comes from the
latest ACP occupancy update for each step. The final prompt totals can include the same
cached prefix many times.

The rest of this guide describes the **HTTP bridge**, which shares a process across
conversations and can persist session references across restarts.

## Sessions

In the default ACP mode, the bridge starts one `agy acp` process on first use and restarts it
if it dies. Every conversation gets an ACP session. Clients send the full history on every request;
the bridge matches the unchanged prefix and sends only the new messages to the existing session.
If the system prompt changes on resume, the bridge compares against the version that ACP session last received in memory (falling back to the committed hash after a restart) and sends a line diff when the diff message is at most half the full system prompt size, falling back to the full text otherwise.
In lean ACP, a changed tool list refreshes the existing session when possible; if refresh fails, the full history is replayed in a new session.

An edited or shorter history, an incompatible model or, in standard ACP, another tool list starts a new session, primed
with the full history. As an exception, switching between `gemini-4-*` models reuses the session
with `session/set_model`; if that fails, the bridge starts a new session. Sessions are reopened
with `session/resume`, then `session/load`. ACP session IDs and message hashes are cached
across bridge restarts; the cache contains no message content and can be disabled with
`AGY_PROXY_SESSION_FILE=off`. OpenCode summaries normally reuse the session without
updating the saved conversation. When the main turn is waiting for a tool result,
an explicit `compaction` request uses the supplied history in a temporary session
without tools. This lets OpenCode finish the summary before sending the result.
Applying the summary changes the history and can require a new ACP session.

Sessions register one MCP server only when the client provides tools. In standard ACP, agy loads
the schemas eagerly and sees the tools directly; OpenCode receives `tool_calls`. In lean ACP, agy
calls tools lazily through `call_mcp_tool` with `ServerName` and `ToolName` fields, and OpenCode
still receives `tool_calls`. The client's system prompt goes in the first prompt of the dialogue,
not in `_meta.antigravity.systemPrompt.append`, which avoids sending long client text through
`append`. Lean adds the schemas and that session's own MCP server name to `append`.
Lean supplies MCP server specs only through ACP, avoiding name-only placeholders that occupy slots.

Lean and native mode run agy with an agent of their own that sets `excludeDefaultComponents`. Without
it, agy adds its own instructions and the list of your global skills (`~/.agents/skills`) to every
model call. With 32 skills that was about 7,600 tokens. Skills still work through OpenCode, which
sends its own list. agy's rule against bypassing access controls stays, in a shorter form.

`agy` only auto-compacts its context around 512K tokens, and `AGY_CLI_AUTO_COMPACT_OVERRIDE` does not affect `agy acp`. When `AGY_PROXY_COMPACT_AT` is set and a `gemini-4-*` ACP turn finishes cleanly at or above that token threshold (and, if a previous compaction measured `postCompact` on its following turn via `acp <id8> after compaction ctx=<n>`, at or above `postCompact + threshold/2` so non-reducing compactions do not re-trigger every turn), the bridge sends `/compact` to the same ACP session in the background between turns without delaying the response already sent to OpenCode, keeping the session busy until compaction completes so any arriving request waits cleanly.

## Tool relay

Each session with tools gets one MCP server entry: this binary run as `agy-acp-bridge mcp-stdio`,
which relays to `POST /mcp` with a random bridge id. In standard ACP, agy sees the client's tools
as `mcp_ocb<N>_<tool>`. In both modes, when the model calls a tool, the bridge ends the HTTP
response with `tool_calls`; the client runs the tool and sends the result in its next request,
which the bridge hands back to the waiting MCP call.

agy keeps each MCP server's schemas under `~/.gemini/antigravity-cli/mcp/<name>/` and never removes
them, so server names come from a fixed pool (`ocb0`…`ocb15`). On a clean shutdown the bridge
removes only the directories it created.

In standard ACP, agy loads the schemas of servers passed over ACP eagerly and injects
`toolSummary` (and similar) arguments into each call; the bridge strips those before the call
reaches the client.

## Permission policy

`session/request_permission` is answered by the bridge. Calls to the session's own MCP server are
allowed. agy's built-in tools are declined unless `AGY_PROXY_ACP_BUILTINS=allow`; the only
exception is agy reading its own tool schemas and saved outputs. Every other MCP server (for
example one configured globally for agy) is always declined. A declined call reaches the model as
"User declined the tool call", so the policy text tells the model what that means.

## Batching

Several tool calls from one model step should reach the client as one response with several
`tool_calls`, so the client runs them side by side. Calls that arrive within 150 ms are always
batched; in ACP mode a batch also stays open (up to `AGY_PROXY_CALL_BATCH_MAX_MS`) while a call agy
has announced has not arrived yet.

In a three-read smoke test on agy 1.5.24, agy asked permission for each MCP call only after the
previous one finished. Calls arrived about 200 ms apart and did not batch. The policy text asks the
model to put independent reads, searches and commands in the same model step, which can still
reduce model calls. See [benchmarks](benchmarks.md#parallel-calls).

## Large results

agy truncates an MCP result above about 10 KiB and saves the rest to `output.txt`, which costs the
model an extra turn to read back. The bridge folds results above `AGY_PROXY_RESULT_CAP` (8800 bytes)
to their head and tail, saves the full text in a private cache file named in the marker, and serves
paged reads of that file locally, without a round trip to the client.

## Prompt trimming

OpenCode's system prompt was 68 KB in one measured session; its `<available_skills>` list and
`<mcp_instructions>` blocks were 47 KB of that. Both are reduced to names (`AGY_PROXY_ACP_TRIM`),
which brought that prompt to 23 KB. In the short-edit benchmark, uncached input fell from roughly
39k to 27k tokens per task. The model can still
load a skill by name and list an MCP server's tools with `search()` in OpenCode's Code Mode.

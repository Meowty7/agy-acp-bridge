# Configuration

The OpenCode plugin defaults to the [native ACP provider](#native-opencode-provider).
See [upgrading from v0.4](#upgrading-from-v04) to keep HTTP. The environment tables below
describe the HTTP server and its launcher. The native provider has its own plugin options.
The `AGY_PROXY_` prefix comes from the project's earlier name and keeps existing setups working.

## Server

| Variable | Default | Meaning |
| --- | --- | --- |
| `AGY_PROXY_BACKEND` | `acp` | `acp`: one long-lived `agy acp` process. `print`: one `agy --print` process per turn, the standalone default before v0.3.2. |
| `AGY_PROXY_HOST` | `127.0.0.1` | Listen address. The bridge speaks plain HTTP; keep it on loopback. |
| `AGY_PROXY_PORT` | `8788` | Listen port. |
| `AGY_PROXY_TOKEN` | — | Local bearer token. Takes precedence over the token file. |
| `AGY_PROXY_TOKEN_FILE` | `${XDG_CONFIG_HOME:-~/.config}/agy-proxy/token` | Token file, created on first start when missing. |
| `AGY_PROXY_RUN_TTL_MS` | `1800000` | A turn with no activity for this long is cancelled. |
| `AGY_PROXY_KEEPALIVE_MS` | `15000` | Send an SSE comment after this much silence on a stream. `0` disables it. |
| `AGY_PROXY_PROMPT_MAX` | `180000` | Largest prompt text sent to agy in one piece. |
| `AGY_PROXY_DESC_MAX` | `600` | Tool descriptions are cut to this many characters (agy reads every schema). |
| `AGY_PROXY_CAVEMAN` | on | `0` drops the built-in "terse output" instruction. |
| `AGY_PROXY_STYLE` | — | Response-style instruction; empty or whitespace-only values are ignored. `AGY_PROXY_CAVEMAN=0` takes precedence. Available since v0.3.2. |
| `AGY_PROXY_AGY_TELEMETRY` | `on` | `off` passes `--disable-telemetry` to `agy` (both ACP and `print` backends) and logs once at startup (`agy telemetry disabled (--disable-telemetry)`); empty or `on` keeps default behavior, and invalid values log one startup warning and keep `on`. With telemetry on, `agy` sends trajectory analytics to `daily-cloudcode-pa.googleapis.com` and event logs to `play.googleapis.com`; prompts still go to Google for generation either way. |
| `AGY_PROXY_DEBUG` | off | Any value enables extra routing logs. |

## ACP backend

| Variable | Default | Meaning |
| --- | --- | --- |
| `AGY_PROXY_ACP_CWD` | `${XDG_CACHE_HOME:-~/.cache}/agy-proxy/acp-cwd` | Working directory for standard ACP's process and sessions. In lean mode, the agy process starts in a temporary directory; this setting still controls session working directories. Keep it out of `/tmp`: agy reads and writes there without asking. |
| `AGY_PROXY_ACP_BUILTINS` | `deny` | `deny` declines agy's own tools (shell, file edits); only reads of the session's own tool schemas and saved output are allowed. `allow` lets them run. This is a permission policy, not an OS sandbox. |
| `AGY_PROXY_ACP_LEAN` | unset | Since v0.3.2, unset or empty selects lean with `AGY_PROXY_ACP_BUILTINS=deny` and standard ACP with `allow`. `0` forces standard; `1` forces lean, but errors with `allow`. |
| `AGY_PROXY_ACP_SLOTS` | `16` | MCP server names (`ocb0`…) per `agy acp` process before it is replaced. |
| `AGY_PROXY_SESSION_FILE` | `${XDG_CACHE_HOME:-~/.cache}/agy-proxy/acp-sessions.json` | ACP session resumption cache (mode 0600); `off` disables persistence. Contains IDs and hashes, not message content. |
| `AGY_PROXY_ACP_TRIM` | `skills,mcp` | Shorten OpenCode's `<available_skills>` and `<mcp_instructions>` blocks to their names. `skills` or `mcp` alone, or `off`. |
| `AGY_PROXY_ACP_HISTORY_IMAGE_THRESHOLD_BYTES` | `0` (off) | When a conversation is replayed in full and earlier images exceed this many base64 bytes, they are replaced by a placeholder. |
| `AGY_PROXY_CALL_BATCH_MAX_MS` | `3000` | Keep a batch of tool calls open this long for calls agy has announced but not yet sent. `0` keeps only the 150 ms window. |
| `AGY_PROXY_CALL_HOLD_MS` | `150000` | A tool call still running after this long answers "Still running" with an id for `wait_result` (agy drops MCP calls after three minutes). |
| `AGY_PROXY_COMPACT_AT` | off | Token threshold (integer with optional `K` or `M` suffix, e.g. `250K`, `0.25M`, `250000`) for automatic background compaction between turns. ACP backend and `gemini-4-*` models only, and only when agy offers `/compact` (standard ACP with `AGY_PROXY_ACP_LEAN=0`, not lean ACP, the default); empty, `0`, or invalid disables it (invalid values log one startup warning). With OpenCode in lean mode, use OpenCode's own compaction instead (`compaction.buffer` in `opencode.json`, e.g. `750000` to compact 1M-window models at about 250K). Runs `/compact` after the turn reply is sent while holding the session busy so the next request waits; after compacting, the next turn records `postCompact` (`acp <id8> after compaction ctx=<n>`) and the next compaction requires `ctx >= threshold` and `ctx >= postCompact + threshold/2`. Logs `acp <id8> compacting ctx=<n> threshold=<n>`, `acp <id8> compacted in=<n> cached=<n> out=<n> ms=<n>`, `acp <id8> after compaction ctx=<n>`, `acp <id8> compaction failed: <reason>`, or (once per session when unavailable) `acp <id8> compaction unavailable: agy does not offer /compact for this agent`, all without message content. |

OpenCode's background compaction (`compaction.background`, on by default) writes the summary ahead of time and keeps everything since that point beside it. Applying the summary can reload a large uncached history into a new agy session (observed 60–190K tokens, 16–120 s). Set `"compaction": { "background": false }` in `opencode.json` to keep about `compaction.keep.tokens` (15K by default) beside the summary and wait for the summary at the threshold.

## Tool results

| Variable | Default | Meaning |
| --- | --- | --- |
| `AGY_PROXY_RESULT_CAP` | `8800` | Tool results longer than this many UTF-8 bytes are folded to head and tail; the full text is saved under `${XDG_CACHE_HOME:-~/.cache}/agy-proxy/spills/` (mode 0600). A later save triggers a cleanup of files older than 24 h, at most once per hour. `0` disables folding. |
| `AGY_PROXY_SPILL_READ_MAX` | `8000` | Page size when the model reads a saved result back. |
| `AGY_PROXY_READ_BUDGET` | `10` | Consecutive read calls before the model is nudged to act on what it has. |
| `AGY_PROXY_BRAIN_DIR` | `~/.gemini/antigravity-cli/brain` | Where agy stores its own oversized outputs, which the bridge reads back locally. |
| `AGY_PROXY_TOON_TOOLS` | — | Experimental, available since v0.3.2. Comma-separated exact tool names enable TOON for matching live ACP client-tool responses (e.g. `AGY_PROXY_TOON_TOOLS=lookup_records`); choose only tools that return datasets. Built-in read, edit, and terminal tool names are excluded, but this does not cover every namespaced alias. Eligible text is at most 32 KiB and a complete JSON array of at least two flat objects with matching fields and representable scalar values. Conversion occurs only when TOON is smaller than compact JSON and the original result with notes fits `AGY_PROXY_RESULT_CAP` (when enabled), preserving normal handling and saving of long results. Each conversion logs `toon live json=<bytes> toon=<bytes>` without result contents. Protocol and schemas do not change. |

## npm launcher

| Variable | Default | Meaning |
| --- | --- | --- |
| `AGY_ACP_BRIDGE_BIN` | — | Use this binary instead of downloading one. For a plugin-managed bridge, set it in the environment used to start the OpenCode server. |
| `AGY_ACP_BRIDGE_CACHE` | `${XDG_CACHE_HOME:-~/.cache}/agy-acp-bridge` | Cache root, including for a custom path; the launcher stores binaries in `<root>/<version>/`. |
| `AGY_ACP_BRIDGE_DOWNLOAD_BASE` | the GitHub release of the package version | Base URL holding the binaries and `SHA256SUMS` (for mirrors). |

With the plugin, set `AGY_PROXY_TOON_TOOLS=lookup_records` in the environment of the process that starts the bridge.

## Install and run

### Native OpenCode provider

Native ACP is the default in v0.5.0. Use OpenCode V2 with Git, Node.js 18+ and the
authenticated `agy` CLI on `PATH`. Merge this entry into `plugins` in your project or
user `opencode.json`. Replace any previous entry for this plugin rather than adding it twice.

```json
{
  "plugins": [
    {
      "package": "github:Meowty7/agy-acp-bridge#semver:^0.5.0::path:opencode",
      "options": { "native": true }
    }
  ]
}
```

For a local checkout, replace the `package` value with the absolute path to its `opencode`
directory. Reload OpenCode, then select **Antigravity Native** or run:

```sh
opencode run -m "antigravity-native/gemini-4-hydrogen#low" "Reply with OK"
```

`native: true` registers a `LanguageModelV3` provider. It starts `agy acp` on demand over
stdio. It needs no bridge port, local bearer token or Go binary. OpenCode's system instructions
go through ACP system metadata. A private per-session MCP relay returns tool calls to
OpenCode for permission checks and execution. Only advertised OpenCode tools are available.
`agy` does not add [its own instructions or your global skills](how-it-works.md#sessions).
Use `AGY_PROXY_AGY_TELEMETRY=off` to pass `--disable-telemetry` to `agy`. Native mode
already separates request types. It does not need `turnHandling` or `hooksOnly`.

Each active conversation has its own process. The plugin reuses it while the history,
model and tools match and most of the system prompt stays the same. The idle timer resets
after each completed reply and defaults to ten minutes. After expiry, a restart or a history change, the plugin
loads the history supplied by OpenCode.

Set `"options": { "native": true, "nativeIdleMinutes": 30 }` to keep
the process available for half an hour. Use a whole number from 1 to 60. A longer
timeout keeps more processes in memory, at about 300 MB each. At most three idle
processes stay open. When a fourth conversation finishes its turn, the plugin closes the
idle process with the smallest context, which costs least to load again. Deleting a
conversation closes its process at once.

Reordering tools or JSON schema keys preserves the session. Changes to tool names,
descriptions or schema values start a new session on the next user turn.

If OpenCode is killed, the private directories of its open sessions stay behind. The
plugin removes any that are more than a week old when it opens a session.

Title and generation requests run separately without tools. HTTP bridge settings for session
files, tool-result folding and TOON do not apply.

**Summaries.** When OpenCode compacts a conversation, its open session writes the summary, without
tools. That session has the whole conversation in the cache, so it reads only the last tool result
and the request. In a test with 38,000 tokens of context, a summary took 9,000 new tokens instead of
38,000. The conversation then continues from the summary in a new session.

A summary needs a session of its own, which loads the whole conversation, in these cases:

- OpenCode writes it in the background, because it leaves out the step in progress. Set
  `"compaction": { "background": false }` in `opencode.json` to avoid it.
- The process has already closed.
- Another model writes it. To choose one, set for example
  `"nativeCompactionModel": "gemini-4-hydrogen-low"` in the plugin's `options`, with the full ACP
  model ID, including the effort suffix for models that have one. OpenCode still shows the
  conversation's model in the summary.

To choose the summary model for every provider, OpenCode has this top-level setting in
`opencode.json`. Remove it to use each conversation's model again.

```json
{
  "agents": {
    "compaction": { "model": "antigravity-native/gemini-4-hydrogen#low" }
  }
}
```

**Step limit.** `agy` sends parallel calls one at a time, so each one uses up one of an
agent's `steps`. Raise that limit for agents that read many files at once. At the limit,
OpenCode asks the model to finish without tools. The plugin passes that request on in the
same ACP session and refuses further calls, so neither that step nor the next message
loads the conversation again.

**Repeated reads in summaries.** Set `nativeCompactReads` to `true` in the native
plugin's `options` to suggest targeted reads and shorten repeated file output in
OpenCode summaries. During each compaction the plugin compares numbered `read` results
by path, line number and exact text. It replaces an unchanged range with a reference
to the earlier read when the reference is shorter. Changed lines, truncation notices,
errors and media stay in the summary input. Each summary starts with an empty index.
This only applies to summaries written in a session of their own.
OpenCode still runs every requested tool and retains its full result. The option is
off by default.

**Live reads.** `nativeReadDedup` controls what the primary model
receives after OpenCode has executed and validated a `read`. It is independent of
`nativeCompactReads`. For an initial measurement, use these plugin options:

```json
{
  "native": true,
  "nativeReadDedup": "observe",
  "nativeMetrics": true
}
```

| `nativeReadDedup` | Behavior |
| --- | --- |
| `off` (default) | Pass through every result without indexing live reads. |
| `observe` | Send the original result and calculate how many bytes adaptive mode would save. |
| `adaptive` | Replace repeated ranges with a shorter reference. Keep new lines, edits and one line on either side of edits. Ask for the same range again to receive it in full. |

`adaptive` can cost more than it saves. In 13 recorded sessions, the model requested
70% of the shortened ranges again, and about two thirds of the bytes removed were sent
anyway. Each extra read can also add a model step that resends the context. Keep it
`off` unless your own sessions show a net saving. `liveSavedBytes` does not subtract
those repeated reads.

The plugin compares fingerprints of the path, line number and current line text.
Every read still runs. OpenCode keeps the complete result for display and history.
Only successful, numbered text reads up to 64 KiB qualify. Errors, images, other
tools and unfamiliar formats pass through. Each primary prompt starts with a fresh
index of up to 8,192 lines. Entries expire after five minutes. A new turn, a context
drop, a deferred tool or a result over 10,000 bytes clears the index. To disable live
deduplication, remove `nativeReadDedup` or set it to `"off"`.

**Metrics.** Set `"nativeMetrics": true` in the same `options` to record one line per
turn, including titles and summaries. The plugin writes it to stderr and to
`$XDG_CACHE_HOME/agy-acp-bridge/native/read-metrics.log` (default cache: `~/.cache`).

| Field | Meaning |
| --- | --- |
| `kind` | `primary`, `compaction`, `title` or `generate`. |
| `reused`, `rebuilt` | Whether the process was already open, and whether the turn continued from the history after its process was lost. |
| `tools`, `large` | Tool calls, and results over 10,000 bytes. |
| `prompts`, `calls` | ACP prompts, and the model calls made to answer them. |
| `input`, `cached`, `output` | Tokens `agy` reports for the whole turn: new input, cached input and output. |
| `ms` | Elapsed time, including tool waits. |
| `repeatedLines`, `savedBytes` | With `nativeCompactReads`, matching lines in the summary input and the bytes removed before ACP chunking. |

`segment=closed` marks a turn that failed or was cut short by an interruption or a summary.
The log omits paths, identifiers and message text, and starts over at 1 MiB. Remove the option
to disable it.

With live reads enabled, metrics also include `liveReads` and `liveBytes` for
eligible results, `wouldSaveBytes` for the simulated reduction and `liveSavedBytes`
for the bytes actually removed. In `observe`, `liveSavedBytes` stays at zero.
The plugin then saves partial counts before a summary in another session
(`segment=compaction`) and when a tool is deferred (`segment=deferred`), so one turn can
produce several lines. Each reports only the additional counts. Sum `liveSavedBytes` and
divide by the sum of `liveBytes` for the actual reduction. A tool awaiting its result has
no read bytes yet. Byte counts exclude protocol overhead and do not measure billed tokens.

**Tool results and interruptions.** Changes to system reminders or tool descriptions between
steps do not invalidate a matching result. The plugin still checks the model, conversation
history, call ID, tool name and arguments.

`agy` saves tool text or an image over 10 KiB to a file and gives the model only its path,
which native mode cannot open. The plugin sends results over 10,000 bytes in a new prompt in
the same ACP session instead, so the model receives them in full. In a test with 90,000 tokens
of context, that context still came from the cache. The full result then stays in the context
and counts in every model call until the next summary.

When a tool takes longer than 150 seconds, the plugin stops the ACP
prompt before the three-minute MCP deadline. OpenCode keeps running the tool. The plugin
waits up to another 30 minutes for the matching result. It passes the remaining parallel
calls, including those `agy` had not sent yet, to OpenCode one at a time, skipping tools
that are no longer available. Once the last call finishes, the plugin sends the verified
results in order in a new prompt in the same ACP session, without resubmitting the original task. Interrupting the turn
discards pending calls and results. In v0.4.0, the pending call expires after three minutes.

A message sent during a turn, a background result or a system update reaches the model with the
next tool result. The plugin sends them in a new prompt in the same ACP session, after the
results of any parallel calls still pending. The conversation stays in the cache.

**System prompt changes.** `agy` takes a system prompt only when an ACP session opens, and opening
one loads the whole conversation again. When a few lines change, as with the memory reminder that the
Engram plugin adds and removes, the plugin keeps the session and sends the model only those lines. It
does so with a `PreInvocation` hook of `agy`, in the private folder that the plugin creates for each
session. A change made during a turn waits for your next message. If the changed lines add up to more
than half of the system prompt, a tool changes or `agy` does not run the hook, that message opens
another session.

If the process is gone when a result arrives, the plugin opens another one with the history
from OpenCode and asks the model to continue without repeating finished calls. This happens
after OpenCode reloads its plugins, or when a tool or permission request outlasts the wait.

A mismatched, repeated or interrupted call returns `AGY_BRIDGE: 409`. Check which tools
finished before continuing: sending the same task again could repeat an edit or command.

`AGY_BRIDGE: 401` means `agy` is signed out. Run `agy` in a terminal, sign in and send
your message again.

**Context meter.** OpenCode uses the last measured step to decide when to compact. The
plugin reports `usage_update.used` for that step, including steps that end in a tool call.
For example, a turn with two reads used 12,329 tokens of context while ACP reported
36,765 tokens across all three model calls. Repeated cache reads count toward the latter.
The provider keeps those turn totals in `usage.raw`; OpenCode 2.5.1 does not display them
as a separate counter.

`agy` 1.6.3 also measures each model call. The plugin reports the output, reasoning and
cached tokens of each step from it, which OpenCode uses for its speed and token counts.
Without that measurement, it estimates the output from the visible text, which leaves out
hidden reasoning. Without `usage_update.used`, it uses final usage only for a single-step
turn. Upgrading does not rewrite measurements saved in older sessions.

### Upgrading from v0.4

The `^0.4.0` range stays on v0.4.x. Finish active turns and save the existing plugin
entry before changing the range to `^0.5.0`. Update the entry in place.

| Plugin options | Provider in v0.5 |
| --- | --- |
| Bare package string or no transport options | `antigravity-native` (direct ACP) |
| `"native": true` | `antigravity-native`, even with old HTTP options |
| `"native": false` | `antigravity` (HTTP) |
| `port`, `tokenFile`, `turnHandling` or `hooksOnly` present, `native` omitted | HTTP compatibility, even for `false` flags |

`providerID` changes the name independently of the transport. For custom HTTP IDs,
set `"native": false` explicitly. `hooksOnly: true` on HTTP skips provider registration.
Manual `providers` entries and the standalone server keep their existing settings.

For Native, replace `antigravity/` with `antigravity-native/` in model references
and agents that should switch. Keep the model name and variant. With a manual HTTP
provider, use distinct provider IDs to keep both available.

To keep the previous HTTP model IDs and have the plugin manage the bridge:

```json
{
  "plugins": [
    {
      "package": "github:Meowty7/agy-acp-bridge#semver:^0.5.0::path:opencode",
      "options": { "native": false }
    }
  ]
}
```

Select **Antigravity** for HTTP. To roll back the plugin version, restore the saved
v0.4 entry and its model references. Reload OpenCode after switching versions.

**Network namespaces on Linux.** The HTTP tool relay launched by `agy` must reach
the bridge on loopback. A wrapper that moves only `agy` into a VPN network namespace
can leave text replies working while tools are unavailable. Use Native for direct
stdio and a local Unix socket, or run the HTTP bridge and relay in the same network
namespace. Keep the listener on loopback.

### Project-only plugin

The README's plugin command installs user-wide. For project-only use, put the same reference in
that project's `opencode.json`:

```json
{
  "plugins": ["github:Meowty7/agy-acp-bridge#semver:^0.5.0::path:opencode"]
}
```

### Standalone port and shell

Standalone defaults to lean ACP on port 8788. To use the port OpenCode probes for an existing bridge:

```sh
AGY_PROXY_PORT=8789 agy-acp-bridge
```

PowerShell:

```powershell
$env:AGY_PROXY_PORT="8789"; agy-acp-bridge
```

The local API uses plain HTTP on `127.0.0.1`; its bearer token is stored at
`${XDG_CONFIG_HOME:-~/.config}/agy-proxy/token` (Windows: `%USERPROFILE%\.config\agy-proxy\token`).
See [Server](#server) for token overrides. From Linux/macOS, send a smoke request:

```sh
curl http://127.0.0.1:8789/v1/chat/completions \
  -H "Authorization: Bearer $(cat "${XDG_CONFIG_HOME:-$HOME/.config}/agy-proxy/token")" \
  -H 'Content-Type: application/json' \
  -d '{"model":"gemini-4-neon-medium","messages":[{"role":"user","content":"Reply with OK"}]}'
```

### Go install and prebuilt binaries

`go install` writes to `GOBIN`, or `GOPATH/bin` when `GOBIN` is unset. Use
`go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@main` to try unreleased changes.
Release files use names such as
`agy-acp-bridge-linux-amd64` (with OS/architecture suffixes; Windows files end in `.exe`). On Unix,
run `chmod +x <filename>` then `./<filename>`; in PowerShell, run `.\<filename>.exe`. When using
the downloaded file directly, replace `agy-acp-bridge` in the startup examples with its full path,
keeping the environment variables shown there. You can also put the binary on `PATH` as
`agy-acp-bridge`.

### Manual OpenCode provider

`agy-acp-bridge opencode-config` prints JSON only. Merge its `providers.antigravity` object into
the user or project `opencode.json` or `opencode.jsonc` and preserve the rest of the file. The
generated provider uses port 8789; standalone defaults to 8788 when `AGY_PROXY_PORT` is unset.
Use `--port` to select another port and `--token-file` to select another token file. Unknown model
IDs fall back to the bridge's default model. npm/pnpm/Bun tarball commands are in
[`opencode/README.md`](../opencode/README.md).

### OpenCode turn handling (opt-in)

For HTTP with the ACP backend, use v0.4.0 or later for both the plugin and the bridge.
Set `turnHandling` on the plugin entry in `opencode.json`. For an existing manual provider:

```json
{
  "plugins": [
    {
      "package": "github:Meowty7/agy-acp-bridge#semver:^0.5.0::path:opencode",
      "options": { "native": false, "providerID": "antigravity", "turnHandling": true, "hooksOnly": true }
    }
  ]
}
```

Use the ID of the provider that points to this bridge. Keep the existing `providers`
entry. `hooksOnly` skips provider registration, token lookup and bridge startup.
Use it for manual providers because they may not be visible during plugin setup.
Upgrade the running bridge before enabling the hooks. Remove the plugin entry to
revert a manual setup.

For a plugin-managed HTTP bridge, keep `"native": false` and add `"turnHandling": true`.
Remove `turnHandling` to disable the hooks.

The plugin sends two headers on `/v1/chat/completions`:

- `X-Agy-Request-Kind`: `primary` identifies regular turns even when the user quotes
  a summary prompt. `compaction` asks for a summary without tools or a new history
  commit. While a tool result is pending, `compaction` uses a temporary session
  so the primary turn can receive the result later. `title` and `generate` use temporary sessions. Without a single recognized
  value the bridge falls back to detecting OpenCode's summary template.
- `X-Agy-Structured-Errors: 1`: terminal failures return an `error` object with a
  numeric `code` and a sanitized `message` starting with `AGY_BRIDGE: `. A stream
  ends with the error event and `[DONE]`; non-streaming requests get an HTTP error.
  The plugin suppresses retries of marked failures on primary and compaction
  requests. Connection errors still use OpenCode's retry policy.

For recognized API errors, the bridge stops on the first 401 or 403 and allows
up to three reported attempts for a 429. A successful retry returns the answer.
OpenCode 2.5.1 handles `generate` retries outside the session hook. For these
streams only, the bridge reports terminal 429 and 502 errors as `code: 424`
(failed dependency) and preserves the original number in `error.bridge_code`.
This prevents OpenCode from submitting the generation again.

Example turn log after a successful retry:

```text
turn kind=primary ctx=4000/1048576 in=100 cached=50 out=10 failures=1
```

`ctx` is context occupancy and capacity. OpenCode uses the occupancy estimate for
compaction. `in`, `cached` and `out` are the `inputTokens`, `cachedReadTokens`
and `outputTokens` counts from completed ACP prompt results. Missing counts appear
as zero. `failures` counts API error reports, including those followed by an answer.

### systemd user service

Adapt this unit to the installed binary path:

```ini
[Unit]
Description=agy-acp-bridge (ACP mode)

[Service]
Environment=AGY_PROXY_PORT=8789
ExecStart=%h/go/bin/agy-acp-bridge
Restart=always

[Install]
WantedBy=default.target
```

Ensure the service's `PATH` contains `agy`. Run one ACP bridge per agy profile: relay names come
from a fixed pool and can collide even when the bridges use different ports.

## Testing lean with the plugin

In HTTP mode the plugin downloads the matching bridge binary and, since v0.3.2, starts it in lean ACP by default.
If OpenCode reuses an already-running bridge, upgrade that bridge separately to use lean.
To compare lean with standard using the released binary, restart the bridge with
`AGY_PROXY_ACP_LEAN=0` for standard or `AGY_PROXY_ACP_LEAN=1` for lean.

To test unreleased changes, run `go install ./cmd/agy-acp-bridge` from the checkout and set
`AGY_ACP_BRIDGE_BIN` to its absolute path in the environment that starts the OpenCode server.
Use a free plugin port to start this binary instead of reusing a bridge. For example, in `opencode.json`:

```json
{
  "plugins": [
    {
      "package": "github:Meowty7/agy-acp-bridge#semver:^0.5.0::path:opencode",
      "options": {
        "native": false,
        "port": 8791,
        "providerID": "antigravity-lean-test"
      }
    }
  ]
}
```

Use or replace this plugin entry in the test profile, do not duplicate it; port 8791 must be free.
The distinct provider ID avoids interfering with `providers.antigravity`; select
`antigravity-lean-test/gemini-4-neon`. Run `AGY_ACP_BRIDGE_BIN=/absolute/path/to/agy-acp-bridge
opencode --standalone` with that profile and checkout configured.

The plugin reuses a recognized bridge only after verifying its token; if verification fails, setup
errors. If another program occupies 8789, the default behavior is to start the plugin-managed bridge
on a free port. With an explicitly configured `port`, it reuses a recognized bridge if its token
verifies and errors if another program occupies that port.

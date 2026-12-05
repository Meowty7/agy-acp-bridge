# agy-acp-bridge

An OpenAI-compatible Go bridge for the official Antigravity ACP CLI, with client-side MCP tools.

Use a local client that speaks Chat Completions to drive `agy acp`. The CLI handles model access and provider sign-in. The client supplies its tool schemas, executes the requested tools under its own permission policy, and returns their results.

```text
Client ── POST /v1/chat/completions ──► Go bridge ── ACP over stdio ──► agy acp
                                          ▲                               │
                                          └── POST /mcp ◄── stdio relay ◄─┘
Client ◄── streamed tool_calls ───────── Go bridge
Client ── tool results in next request ─► Go bridge ──► waiting relay
```

## Build and check offline

On Linux, with the Go toolchain specified in `go.mod` (Go 1.27) and a C compiler for the race detector:

```sh
go vet ./...
go test -race ./...
go build -o agy-acp-bridge .
```

The module uses only the standard library. The tests use synthetic messages, temporary loopback listeners, and stand-ins for `agy`; they need no provider account, credentials, or installed Antigravity CLI.

## Connect a client

For real requests, install the official Antigravity CLI separately, sign in through the CLI, and make `agy` available on `PATH`. Start the bridge in ACP mode:

```sh
AGY_PROXY_BACKEND=acp ./agy-acp-bridge
```

Set the client's base URL to `http://127.0.0.1:8788/v1`. For its API key, use the bridge's local token. By default the bridge generates this token at first startup in `${XDG_CONFIG_HOME:-$HOME/.config}/agy-proxy/token`. This token authenticates local POST requests; it is separate from provider credentials.

| Endpoint | Purpose |
| --- | --- |
| `GET /health` | Returns `{"ok":true}` when the bridge is listening; does not check provider sign-in. |
| `GET /v1/models` | Lists model identifiers known to this build. Availability depends on the CLI and account. |
| `POST /v1/chat/completions` | Accepts `messages`, `model` and `stream`. Use `stream: true` for client tools. |
| `POST /mcp` | Internal MCP endpoint for tool discovery and calls; the ACP relay identifies its session here. |

POST requests require `Authorization: Bearer <local-token>`, `Content-Type: application/json`, and no browser `Origin`. For example, with the default token file:

```sh
curl http://127.0.0.1:8788/v1/chat/completions \
  -H "Authorization: Bearer $(cat "${XDG_CONFIG_HOME:-$HOME/.config}/agy-proxy/token")" \
  -H 'Content-Type: application/json' \
  -d '{"messages":[{"role":"user","content":"Reply with hello."}]}'
```

For tool-enabled conversations, send a stable `X-Opencode-Session-Id` and the conversation history. When the stream finishes with `tool_calls`, append the assistant tool calls and one `role: "tool"` message per result, using its `tool_call_id`, then send the next request.

## Configuration

| Environment variable | Default | Use |
| --- | --- | --- |
| `AGY_PROXY_BACKEND` | `print` | Select `acp` for a persistent ACP process and a relay per tool-enabled session. `print` launches `agy --print` per turn and relies on separately configured MCP access and Linux `ss` for tool routing. |
| `AGY_PROXY_HOST`, `AGY_PROXY_PORT` | `127.0.0.1`, `8788` | Local listening address. The bridge serves plain HTTP; use loopback. |
| `AGY_PROXY_TOKEN`, `AGY_PROXY_TOKEN_FILE` | Generated file (above) | Supply a local bearer token or override the file location. The environment token takes precedence. |
| `AGY_PROXY_ACP_CWD` | `${XDG_CACHE_HOME:-$HOME/.cache}/agy-proxy/acp-cwd` | Working directory for ACP sessions. Use a dedicated directory outside `/tmp`. |
| `AGY_PROXY_ACP_BUILTINS` | `deny` | Decline CLI built-in tool permission requests except reads of the session's own schemas and saved output. `allow` permits built-ins. This policy applies to permission requests; it is not an OS sandbox. |
| `AGY_PROXY_ACP_SLOTS` | `16` | Number of relay names per CLI process. The bridge recycles the idle process when the pool is exhausted. |
| `AGY_PROXY_ACP_TRIM` | `skills,mcp` | Shorten recognized skill and MCP catalogs in system messages. Set `off` to preserve their full text. |
| `AGY_PROXY_RESULT_CAP` | `8800` | Byte limit for inline ACP tool-result text. Longer results retain an excerpt and a path under the local `agy-proxy/spills` cache. `0` disables folding. |

## Scope and attribution

This implements a subset of the OpenAI Chat Completions API. Non-streaming requests return text without client tool calls. The model list is static; unknown model IDs fall back to the bridge default. Run only one ACP bridge per CLI profile because relay names share the CLI's on-disk namespace.

Antigravity and its official `agy` CLI are separate from this independent bridge. This project does not distribute the CLI and is not affiliated with or endorsed by its provider or OpenAI.

# agy-acp-bridge

[![CI](https://img.shields.io/github/actions/workflow/status/Meowty7/agy-acp-bridge/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/Meowty7/agy-acp-bridge/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Meowty7/agy-acp-bridge?style=flat-square)](https://github.com/Meowty7/agy-acp-bridge/releases/latest)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat-square)](go.mod)
[![Platforms](https://img.shields.io/badge/platforms-Linux%20%7C%20Windows%20%7C%20macOS-64748B?style=flat-square)](#install)

**English** | [Español](README.es.md)

An OpenAI-compatible Go bridge for the official Antigravity ACP CLI, with client-side MCP tools.

With ACP and streaming, OpenCode or another Chat Completions client receives `tool_calls`,
applies its own permissions, runs the approved tools, and returns the results.
`agy` handles model access and sign-in. The bridge's bearer token protects only the local HTTP API.

```text
Client ── POST /v1/chat/completions ──► bridge ── ACP over stdio ──► agy acp ──► model
   ▲                                       ▲                            │
   │                                       └── POST /mcp ◄── relay ◄────┘  (tool calls)
   └──── streamed tool_calls ──────────────┘
```

- One long-lived `agy acp` process shared by all conversations; only new messages are sent per turn.
- The client's tools reach the model as MCP tools; agy's own built-in tools are declined by default.
- Large tool results are folded to stay under agy's inline limit; the full text stays readable.
- OpenCode's skill and MCP catalogs are shortened before they reach agy. In the short-edit benchmark this saved about 12k uncached input tokens per task.
- Streams send SSE keep-alives during long turns.

> [!NOTE]
> **ACP mode** (`AGY_PROXY_BACKEND=acp`, recommended) supports **Linux, Windows, and macOS** (`amd64` and `arm64`).
> Legacy `print` mode relies on Linux `ss` for tool routing.

## Install

You also need the official Antigravity CLI (`agy`), signed in, on `PATH`.

**Go** (Go 1.27 or newer):

```sh
go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest
```

**npm, pnpm or Bun**, from the tarball attached to each GitHub release:

```sh
npm  install -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.0/meowty7-agy-acp-bridge-0.3.0.tgz
pnpm add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.0/meowty7-agy-acp-bridge-0.3.0.tgz
bun  add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.0/meowty7-agy-acp-bridge-0.3.0.tgz
```

The package is a small launcher with no install scripts. On first run it downloads the
binary for your OS and architecture from the same release, checks it against `SHA256SUMS`, and
caches it under `~/.cache/agy-acp-bridge/<version>/` (or `%LOCALAPPDATA%\agy-acp-bridge\<version>\`
on Windows). Details: [npm/README.md](npm/README.md).

**Prebuilt binary**: download the binary for your platform (`linux`, `windows`, or `darwin`,
`amd64` or `arm64`) and `SHA256SUMS` from the
[releases page](https://github.com/Meowty7/agy-acp-bridge/releases), then verify its checksum.

## Quick start

```sh
AGY_PROXY_BACKEND=acp AGY_PROXY_PORT=8789 agy-acp-bridge
```

The bridge listens on `127.0.0.1` and writes a local bearer token to
`${XDG_CONFIG_HOME:-~/.config}/agy-proxy/token` on first start. That token only protects the local
HTTP API; it is not a provider credential.

```sh
curl http://127.0.0.1:8789/v1/chat/completions \
  -H "Authorization: Bearer $(cat ~/.config/agy-proxy/token)" \
  -H 'Content-Type: application/json' \
  -d '{"model":"gemini-4-neon-medium","messages":[{"role":"user","content":"Reply with OK"}]}'
```

### OpenCode

**Option 1: OpenCode V2 plugin**

OpenCode uses Git to install this plugin from GitHub. Make sure `git` is on your `PATH`.
Add the package to `plugins` in your project's `opencode.json` (or `~/.config/opencode/opencode.json`):

```jsonc
{
  "$schema": "https://opencode.ai/config.json",
  "plugins": [
    "github:Meowty7/agy-acp-bridge#v0.3.0::path:npm"
  ]
}
```

OpenCode registers the `antigravity` provider with eight model families and their available
effort variants. It reuses an ACP bridge (v0.3.0 or later) on `127.0.0.1:8789` when it can verify
that the bridge has the local token.
Otherwise, if no bridge is running, the plugin downloads, verifies, and starts the Go binary
automatically. This works without manually installing an `.exe` on Windows.
The plugin leaves your default model and any existing `providers.antigravity` entry in place.
The authenticated `agy` CLI is still required.

**Option 2: Standalone bridge + manual provider config**

Generate the provider configuration for OpenCode V2:

```sh
agy-acp-bridge opencode-config
```

Merge `providers.antigravity` from the output into your project's `opencode.json` or
`opencode.jsonc`, or into `~/.config/opencode/opencode.json` for user-wide access
(`$XDG_CONFIG_HOME/opencode/` if set). Keep the rest of the file. The command only
prints JSON; it does not read your token, edit configuration, or start a service.
Use `--port` or `--token-file` if the running bridge uses a different port or token file.

The generated catalog has one entry per model family, with effort variants where
supported. For example, this is the Neon entry within the provider:

```jsonc
{
  "providers": {
    "antigravity": {
      "name": "Antigravity",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": {
        "baseURL": "http://127.0.0.1:8789/v1",
        "apiKey": "{file:~/.config/agy-proxy/token}"
      },
      "models": {
        "gemini-4-neon": {
          "name": "Gemini 4 Neon",
          "modelID": "gemini-4-neon-medium",
          "capabilities": {
            "tools": true,
            "input": ["text", "image"],
            "output": ["text"],
            "reasoning": { "supported": true, "effort": ["low", "medium", "high", "xhigh"] }
          },
          "limit": { "context": 1000000, "output": 65536 }
        }
      }
    }
  }
}
```

Select `antigravity/gemini-4-neon#high` for high effort, for example. Without a variant,
OpenCode sends the configured `modelID`, which uses medium effort. For other model families,
set `modelID` to an ID listed by `agy models` and list only the effort levels it offers.
To make Neon the default, run `agy-acp-bridge opencode-config --set-default` and
also merge the top-level `model` field into the chosen scope. The usual output
omits that field and leaves your current default in place.

If you're upgrading from a catalog that lists each effort as a separate model,
change saved agent or command selectors such as `antigravity/gemini-4-neon-high`
to `antigravity/gemini-4-neon#high` before removing the old entries.

### systemd user service

```ini
[Unit]
Description=agy-acp-bridge (ACP mode)

[Service]
Environment=AGY_PROXY_BACKEND=acp
Environment=AGY_PROXY_PORT=8789
ExecStart=%h/go/bin/agy-acp-bridge
Restart=always

[Install]
WantedBy=default.target
```

Make sure the service's `PATH` contains `agy`. Run one ACP bridge per agy profile: relay names
share agy's on-disk namespace.

## Performance

In a clean OpenCode profile, the bridge completed one multi-file exploration task in
57.4 s versus 72.8 s with `agy` CLI. For a short edit, the CLI used fewer tokens
(43.9k versus 68.3k), with similar times. Both setups passed every check in three
runs per task. See [benchmarks](docs/benchmarks.md#clean-profile-baseline) for token
breakdowns, method, and limits.

## Documentation

| Document | Contents |
| --- | --- |
| [docs/configuration.md](docs/configuration.md) | Every environment variable and its default |
| [docs/how-it-works.md](docs/how-it-works.md) | Sessions, tool relay, permission policy, batching, result folding, prompt trimming |
| [docs/benchmarks.md](docs/benchmarks.md) | Measured time and tokens against the plain CLI, with methodology and limits |

## Development

```sh
go vet ./... && go test -race ./...   # offline: a fake agy, loopback listeners, no account needed
node --test npm/test/launcher.test.js # npm launcher
scripts/release-assets.sh 0.3.0 dist  # platform binaries, SHA256SUMS, npm tarball
```

Pushing a `v*` tag builds the assets and creates a draft release. Review the test results and
attached binaries, checksums, and package tarball before publishing with
`gh release edit <tag> --draft=false`.

## Scope and terms

This implements a subset of the OpenAI Chat Completions API (`/v1/chat/completions`,
`/v1/models`). Non-streaming requests return text without client tool calls. Unknown model IDs fall
back to the default model.

Antigravity and its `agy` CLI belong to their provider. This independent project does not
distribute the CLI and is not affiliated with or endorsed by its provider or OpenAI. You are
responsible for using your account within the provider's terms; read the
[Antigravity FAQ](https://antigravity.google/docs/faq) on third-party harnesses before using a
personal subscription through any bridge.

## License

No license has been chosen yet. Until one is added, the default copyright rules apply.

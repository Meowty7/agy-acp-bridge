# agy-acp-bridge

[![CI](https://img.shields.io/github/actions/workflow/status/Meowty7/agy-acp-bridge/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/Meowty7/agy-acp-bridge/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Meowty7/agy-acp-bridge?style=flat-square)](https://github.com/Meowty7/agy-acp-bridge/releases/latest)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat-square)](go.mod)
[![License](https://img.shields.io/badge/license-MIT-64748B?style=flat-square)](LICENSE)

**English** | [Español](README.es.md)

`agy-acp-bridge` connects OpenCode to the official Antigravity CLI. Sign in with `agy` and
make sure it is on `PATH`. OpenCode runs tools under its own permissions.

The plugin uses a local HTTP bridge by default. Since v0.4.0 you can also connect directly
to `agy acp` with the native provider. For other OpenAI-compatible clients, use the
[standalone HTTP bridge](#install-the-standalone-bridge) (Linux, Windows, macOS; `amd64`/`arm64`).

## Quick start with OpenCode

The plugin additionally requires OpenCode V2, Git on `PATH` and GitHub access for the `github:` URL.

```sh
opencode plugin add "github:Meowty7/agy-acp-bridge#semver:^0.4.0::path:opencode"
```

This registers **Antigravity** over HTTP. If you already use `^0.3.8`, change the version
in your existing plugin entry to `^0.4.0` and reload OpenCode. See
[project-only installation](docs/configuration.md#project-only-plugin) and
[optional HTTP turn handling](docs/configuration.md#opencode-turn-handling-opt-in).

### Native provider (preview)

For direct ACP over stdio, put this entry in `plugins` in `opencode.json` **instead of**
the plugin string above. You need Node.js 18+ on `PATH` for the tool relay.

```json
{
  "plugins": [
    {
      "package": "github:Meowty7/agy-acp-bridge#semver:^0.4.0::path:opencode",
      "options": { "native": true }
    }
  ]
}
```

Reload OpenCode and select **Antigravity Native**, or try:

```sh
opencode run -m "antigravity-native/gemini-4-hydrogen#low" "Reply with OK"
```

Native mode needs no Go binary, HTTP port or bridge token. The context meter uses the latest
ACP window size in use, even when a turn makes several tool calls. See
[session reuse, limits and switching back to HTTP](docs/configuration.md#native-opencode-provider-preview).

## Install the standalone bridge

Download a [prebuilt binary](https://github.com/Meowty7/agy-acp-bridge/releases) (no Git required), or use Go 1.27+:

```sh
go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest
```

See [binary paths and names](docs/configuration.md#go-install-and-prebuilt-binaries). The npm/pnpm/Bun tarball is documented in
[opencode/README.md](opencode/README.md).

## Standalone quick start

Start the standalone bridge on port 8789, the port OpenCode looks for when reusing a bridge:

```sh
AGY_PROXY_PORT=8789 agy-acp-bridge
```

The example above uses `http://127.0.0.1:8789/v1`; the standalone server defaults to port 8788.
For Windows, manual OpenCode configuration, tokens and systemd, see
[standalone configuration](docs/configuration.md#install-and-run).

## How it works

The HTTP bridge keeps one `agy acp` process,
gives each conversation its own agy session and sends agy only the messages it has not seen. Tools
run in OpenCode under its own permissions: agy calls them through an MCP relay in the bridge. Since
v0.3.2 the bridge uses lean ACP by default, so agy offers the model only OpenCode's tools, not its
built-in ones. Native mode starts a separate `agy acp` process per active conversation.
Details are in [How it works](docs/how-it-works.md).

## Recommended OpenCode settings

The plugin declares a 1M-token window for the Gemini models, so OpenCode only compacts near 850K
tokens and agy compacts first, near 512K. Until then, every model call re-reads the whole context.
To compact earlier and keep compactions short, add this to `opencode.json`:

```jsonc
{
  "compaction": {
    "buffer": 750000,
    "background": false
  }
}
```

- `buffer: 750000` compacts 1M-window models at about 250K tokens. Models whose window is 750K or
  smaller ignore it and keep OpenCode's default.
- `background: false` writes the summary when compaction is due. With the HTTP bridge, a summary
  written in the background still waits for the running turn in the same agy session, and
  everything that happened after it started is kept beside it, so each compaction reloaded
  60–190K tokens into a new agy session in our measurements. Without background summaries,
  OpenCode keeps about 15K recent tokens.

Both settings apply to every model in OpenCode. See OpenCode's
[compaction settings](https://opencode.ai/docs/compaction/).

## Optional settings

Set these in the environment OpenCode starts with (plugin) or in the bridge's environment
(standalone). Only the telemetry setting below also applies to native mode.

| Variable | Effect |
| --- | --- |
| `AGY_PROXY_AGY_TELEMETRY=off` | Starts `agy` with `--disable-telemetry`: no trajectory analytics or event logs are sent to Google. Prompts still go to Google for generation. |
| `AGY_PROXY_TOON_TOOLS` | Experimental. Converts eligible results of the listed client tools to TOON ([tool results](docs/configuration.md#tool-results)). |
| `AGY_PROXY_ACP_LEAN=0` | Standard ACP: agy's built-in tools and commands stay available. |
| `AGY_PROXY_COMPACT_AT` | Standard ACP only: compacts a Gemini session between turns once it reaches this size, for example `250K`. In lean ACP agy does not offer `/compact`; use OpenCode's compaction instead. |
| `AGY_PROXY_BACKEND=print` | Legacy standalone backend (`agy -p`). |

All settings are in the [configuration guide](docs/configuration.md).

## Performance

OpenCode 2.4.5 used a clean profile and manually configured provider (no plugin), with a prewarmed ACP lean bridge built at `35adfda`. Values are medians of three runs per task and setup; this compares the full OpenCode + bridge stack with the direct CLI:

| Task | Full OpenCode + bridge (ACP lean) | Direct `agy` CLI |
| --- | ---: | ---: |
| Multi-file exploration | 99,285 tokens | 249,171 tokens |
| Short edit | 29,266 tokens | 43,300 tokens |

Totals include cache reads and are not quota measurements. See [benchmark method and limits](docs/benchmarks.md#clean-profile-baseline).

## Documentation

[Configuration](docs/configuration.md) · [How it works](docs/how-it-works.md) · [Benchmarks](docs/benchmarks.md)

## Development

Run `go vet ./... && go test -race ./...` and `npm --prefix opencode test`.

## Scope and terms

This implements a subset of the OpenAI Chat Completions API (`/v1/chat/completions`,
`/v1/models`). Non-streaming requests return text without client tool calls. Unknown model IDs fall
back to the default model.

Antigravity and its `agy` CLI belong to their provider. This independent project does not
distribute the CLI and is not affiliated with or endorsed by its provider or OpenAI.

The [Antigravity FAQ](https://antigravity.google/docs/faq#can-i-use-third-party-software-such-as-claude-code-openclaw-or-opencode-with-my-antigravity-account)
permits running the unmodified Antigravity harness through its supported interfaces, including
wrapping it in a third-party UI through ACP. It does not permit using Antigravity credentials
directly in third-party software, repurposing the harness as "a raw model proxy for an external
agent loop or inference backend", or sharing entitlements across users. It says violations may
suspend your Antigravity access, with an appeal path and no effect on the rest of your Google
account, and suggests a Gemini API key for third-party agents that call models directly. This bridge runs the official `agy acp` process and does not
read its credentials, but your client, not `agy`, runs the tools. We make no claim about how
the provider classifies this setup. You are responsible for using your account within the
provider's terms; read the FAQ before using a personal subscription through any bridge.

## License

[MIT](LICENSE)

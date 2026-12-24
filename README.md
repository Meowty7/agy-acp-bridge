# agy-acp-bridge

[![CI](https://img.shields.io/github/actions/workflow/status/Meowty7/agy-acp-bridge/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/Meowty7/agy-acp-bridge/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Meowty7/agy-acp-bridge?style=flat-square)](https://github.com/Meowty7/agy-acp-bridge/releases/latest)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat-square)](go.mod)
[![License](https://img.shields.io/badge/license-MIT-64748B?style=flat-square)](LICENSE)

**English** | [Español](README.es.md)

`agy-acp-bridge` connects OpenCode to the official Antigravity CLI. Sign in with `agy` and
make sure it is on `PATH`. OpenCode runs tools under its own permissions.

Starting with v0.5.0, the OpenCode plugin connects directly to `agy acp` by default.
For other OpenAI-compatible clients, use the
[standalone HTTP bridge](#install-the-standalone-bridge) (Linux, Windows, macOS; `amd64`/`arm64`).

## Quick start with OpenCode

Use OpenCode V2 with Git and Node.js 18+ on `PATH`. Installation requires GitHub access.

```sh
opencode plugin add "github:Meowty7/agy-acp-bridge#semver:^0.5.0::path:opencode"
```

Select **Antigravity Native** in OpenCode, or try:

```sh
opencode run -m "antigravity-native/gemini-4-hydrogen#low" "Reply with OK"
```

Native mode needs no Go binary, HTTP port or bridge token. See
[project-only installation](docs/configuration.md#project-only-plugin) and
[session reuse, compaction and optional read deduplication](docs/configuration.md#native-opencode-provider).

### Upgrading from v0.4

Change `^0.4.0` to `^0.5.0` in the existing plugin entry. To switch to Native,
select `antigravity-native/…` in your models and agents. To keep **Antigravity**
and existing `antigravity/…` model IDs over HTTP, use this entry in `opencode.json`:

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

Keep any custom HTTP settings. See the [migration guide](docs/configuration.md#upgrading-from-v04)
for legacy options, manual providers and rollback.

## Install the standalone bridge

Download a [prebuilt binary](https://github.com/Meowty7/agy-acp-bridge/releases) (no Git required), or use Go 1.27+:

```sh
go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest
```

See [binary paths and names](docs/configuration.md#go-install-and-prebuilt-binaries). The npm/pnpm/Bun tarball is documented in
[opencode/README.md](opencode/README.md).

## Standalone quick start

Start the standalone bridge on port 8789, which the OpenCode plugin checks in HTTP mode:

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
- `background: false` writes the summary when compaction is due and keeps about 15K recent
  tokens. Background summaries also keep everything that happened after the summary started.
  In our HTTP tests this reloaded 60–190K tokens into a new agy session. In native mode, a
  background summary also reads the whole conversation again instead of using its cache.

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

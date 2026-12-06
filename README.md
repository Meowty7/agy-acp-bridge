# agy-acp-bridge

[![CI](https://img.shields.io/github/actions/workflow/status/Meowty7/agy-acp-bridge/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/Meowty7/agy-acp-bridge/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Meowty7/agy-acp-bridge?style=flat-square)](https://github.com/Meowty7/agy-acp-bridge/releases/latest)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat-square)](go.mod)
[![License](https://img.shields.io/badge/license-MIT-64748B?style=flat-square)](LICENSE)

**English** | [Español](README.es.md)

`agy-acp-bridge` exposes your authenticated `agy` as an OpenAI-compatible API. With streaming ACP, OpenCode runs tools under its own permissions. One `agy acp` process serves multiple conversations; the bridge resumes its ACP session when possible.

Choose the OpenCode plugin or a standalone OpenAI-compatible endpoint on `127.0.0.1` (Linux, Windows, macOS; `amd64`/`arm64`).
Both paths require the official `agy` CLI authenticated and on `PATH`.

## Quick start with OpenCode

The plugin additionally requires OpenCode V2, Git on `PATH` and GitHub access for the `github:` URL.

```sh
opencode plugin add "github:Meowty7/agy-acp-bridge#semver:^0.3.1::path:opencode"
```

For a project-only install, see [project plugin configuration](docs/configuration.md#install-and-run).

## Install the standalone bridge

Download a [prebuilt binary](https://github.com/Meowty7/agy-acp-bridge/releases) (no Git required), or use Go 1.27+:

```sh
go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest
```

`@latest` currently installs v0.3.1. Use `go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@main`
or a source checkout for lean and TOON. See
[binary paths and names](docs/configuration.md#go-install-and-prebuilt-binaries). npm/pnpm/Bun tarball install is in
[opencode/README.md](opencode/README.md).

## Standalone quick start

Standalone defaults to `print`; select ACP to use the persistent `agy acp` backend on port 8789:

```sh
AGY_PROXY_BACKEND=acp AGY_PROXY_PORT=8789 agy-acp-bridge
```

The example above uses `http://127.0.0.1:8789/v1`; the standalone server defaults to port 8788.
For Windows, manual OpenCode configuration, tokens and systemd, see
[standalone configuration](docs/configuration.md#install-and-run).

## How it works

Packaged v0.3.1 binaries do not include lean or TOON. In current-source ACP, unset/empty `AGY_PROXY_ACP_LEAN` selects lean with `AGY_PROXY_ACP_BUILTINS=deny` (default) and standard with `allow`; `=0` forces standard, while `=1` errors with `allow`. TOON requires source that includes it and stays off unless `AGY_PROXY_TOON_TOOLS` lists exact comma-separated names of eligible client tools; it applies to matching results during live ACP, not `print`, and is per tool, not per model. See [lean binary setup](docs/configuration.md#testing-lean-with-the-plugin) and [tool-result configuration](docs/configuration.md#tool-results).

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

Run `go vet ./... && go test -race ./...` and `node --test opencode/test/launcher.test.js`.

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

# agy-acp-bridge

[![CI](https://img.shields.io/github/actions/workflow/status/Meowty7/agy-acp-bridge/ci.yml?branch=main&style=flat-square&label=ci)](https://github.com/Meowty7/agy-acp-bridge/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Meowty7/agy-acp-bridge?style=flat-square)](https://github.com/Meowty7/agy-acp-bridge/releases/latest)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8?style=flat-square)](go.mod)
[![License](https://img.shields.io/badge/license-MIT-64748B?style=flat-square)](LICENSE)
[![Platforms](https://img.shields.io/badge/platforms-Linux%20%7C%20Windows%20%7C%20macOS-64748B?style=flat-square)](#install-the-standalone-bridge)

**English** | [Español](README.es.md)

Use Antigravity models in OpenCode through your signed-in `agy` CLI.

This Go bridge connects the official Antigravity ACP CLI to OpenCode and other OpenAI-compatible clients.

- With streaming ACP, OpenCode applies its own permissions to tool calls when you use Antigravity.
- A long-lived `agy acp` process serves conversations; each conversation has an ACP session that sends only new messages per turn when reusable.
- Choose the OpenCode plugin or a local OpenAI-compatible endpoint over ACP. ACP supports Linux, Windows, and macOS (`amd64` and `arm64`).

Install: [OpenCode plugin](#quick-start-with-opencode) · [standalone bridge](#install-the-standalone-bridge)

## Quick start with OpenCode

Requirements:

- OpenCode V2 (tested with 2.4.5), `git` on `PATH`, and GitHub access for the `github:` install command. OpenCode uses Git to install the plugin.
- The official [Antigravity CLI](https://antigravity.google/docs/install) (`agy`, tested with
  1.5.25), signed in, on `PATH`. When you're signed in, `agy usage` shows your quota.

```sh
opencode plugin add "github:Meowty7/agy-acp-bridge#semver:^0.3.1::path:opencode"
```

The command works the same in Bash, zsh, PowerShell, and `cmd.exe`. It adds the plugin to your
user-wide OpenCode configuration. In that string, `#semver:^0.3.1` installs the newest 0.3.x
release, and `::path:opencode` names the repository folder that holds the plugin. OpenCode
installs the plugin itself, whichever package manager you use. Neither Node.js nor the
standalone install below is needed.

OpenCode checks for new 0.3.x releases at startup and installs them. To stay on one release, pin
a tag instead: `github:Meowty7/agy-acp-bridge#v0.3.1::path:opencode`. To update a pinned install,
change it to the new tag. To migrate an older `::path:npm` reference, remove that plugin entry and
add the `::path:opencode` reference.

To enable it for one project only, add the same string to that project's `opencode.json`
instead:

```jsonc
{
  "$schema": "https://opencode.ai/config.json",
  "plugins": ["github:Meowty7/agy-acp-bridge#semver:^0.3.1::path:opencode"]
}
```

Then open `/models` and type `Antigravity`. You should see eight model families, each with its
effort variants (`low`, `medium`, `high`, `xhigh` where available). The screenshot shows the
three Gemini families:

![OpenCode's /models picker filtered to Antigravity's Gemini 4 Neon, Carbon, and Hydrogen models](docs/images/opencode-model-picker.png)

What the plugin does:

- **Downloads:** on first load, the bridge binary for your platform from the matching GitHub
  release. It needs access to GitHub. On Windows, you don't install an `.exe` yourself.
- **Checks:** the binary against that release's `SHA256SUMS`. That catches a damaged download,
  not a compromised release. From v0.3.1, each release file also has a GitHub build provenance
  attestation showing that this repository's release workflow built it from a tag. The plugin
  doesn't check it; you can, with `gh attestation verify <file> --repo Meowty7/agy-acp-bridge`.
- **Runs:** the bridge on `127.0.0.1` in ACP mode, with no environment variables to set, and
  stops its child process when the OpenCode server that launched it stops.
- **Reuses:** a recognized bridge on `127.0.0.1:8789` after verifying its token; if verification
  fails, setup errors. If another program uses that port, the plugin starts on a free port by
  default. An explicitly configured `port` is tried as-is and errors if another program occupies it. See
  [port and reuse behavior](docs/configuration.md#testing-lean-with-the-plugin).
- **Leaves alone:** your default model and any existing `providers.antigravity` entry.

## Install the standalone bridge

This section installs the standalone bridge, for other clients or a manually configured
provider. You don't need it for the OpenCode plugin. The official Antigravity CLI (`agy`),
signed in, must be on `PATH`.

**Go** (Go 1.27 or newer):

```sh
go install github.com/Meowty7/agy-acp-bridge/cmd/agy-acp-bridge@latest
```

The installed binary goes to `GOBIN` or `GOPATH/bin` (default `~/go/bin`); add that directory to
`PATH` or invoke the binary by its full path.

**npm, pnpm or Bun**, from the tarball attached to each GitHub release:

```sh
npm  install -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.1/meowty7-agy-acp-bridge-0.3.1.tgz
pnpm add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.1/meowty7-agy-acp-bridge-0.3.1.tgz
bun  add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.1/meowty7-agy-acp-bridge-0.3.1.tgz
```

The launcher normally requires Node.js 18 or newer. To run without a global install, use `npx`
or `pnpm dlx` with the tarball URL, or run Bun with
`bunx --bun -p @meowty7/agy-acp-bridge@<url> agy-acp-bridge` (tested with the v0.3.1 tarball).
The original `bunx -p <url> agy-acp-bridge` form also works.

The package is a small launcher with no install scripts. On first run it downloads the
binary for your OS and architecture from the same release, checks it against `SHA256SUMS`, and
caches it under `~/.cache/agy-acp-bridge/<version>/` (or `%LOCALAPPDATA%\agy-acp-bridge\<version>\`
on Windows). Details: [opencode/README.md](opencode/README.md).

**Prebuilt binary**: Downloading a prebuilt binary does not require Git. Get the binary for your platform (`linux`, `windows`, or `darwin`,
`amd64` or `arm64`) and `SHA256SUMS` from the
[releases page](https://github.com/Meowty7/agy-acp-bridge/releases), then verify its checksum.
From v0.3.1, you can also confirm where it was built with
`gh attestation verify <file> --repo Meowty7/agy-acp-bridge`.
Run the downloaded filename directly (on Unix, use `chmod +x <filename>` and `./<filename>`;
in PowerShell, use `.\<filename>.exe`), or put it on `PATH` as `agy-acp-bridge`.

## Standalone quick start

Standalone starts in legacy `print` mode unless you choose ACP; set `AGY_PROXY_BACKEND=acp` to use ACP.

**Linux / macOS:**

```sh
AGY_PROXY_BACKEND=acp AGY_PROXY_PORT=8789 agy-acp-bridge
```

**Windows (PowerShell):**

```powershell
$env:AGY_PROXY_BACKEND="acp"; $env:AGY_PROXY_PORT="8789"; agy-acp-bridge
```

The bridge listens on `127.0.0.1` and writes a local bearer token to
`${XDG_CONFIG_HOME:-~/.config}/agy-proxy/token` (`%USERPROFILE%\.config\agy-proxy\token` on
Windows) on first start. That token only protects the local
HTTP API; it is not a provider credential.

From another Linux/macOS terminal, send a smoke-test request:

```sh
curl http://127.0.0.1:8789/v1/chat/completions \
  -H "Authorization: Bearer $(cat "${XDG_CONFIG_HOME:-$HOME/.config}/agy-proxy/token")" \
  -H 'Content-Type: application/json' \
  -d '{"model":"gemini-4-neon-medium","messages":[{"role":"user","content":"Reply with OK"}]}'
```

### OpenCode

**Option 1: OpenCode V2 plugin.** See [Quick start with OpenCode](#quick-start-with-opencode).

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

Select `antigravity/gemini-4-neon#high` for high effort, for example. Without a selected
variant, OpenCode uses the configured `modelID` (medium effort in this Neon example). For other model families,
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

`ExecStart` assumes `go install`; adjust the path if you installed another way. Make sure the
service's `PATH` contains `agy`. Run one ACP bridge per agy profile: relay names
share agy's on-disk namespace.

## How it works

With streaming ACP, OpenCode or another Chat Completions client receives `tool_calls`, applies its own permissions, runs approved tools, and returns results. `agy` handles model access and sign-in; the bridge's bearer token protects only the local HTTP API.

```text
Client ── POST /v1/chat/completions ──► bridge ── ACP over stdio ──► agy acp ──► model
   ▲                                       ▲                            │
   │                                       └── POST /mcp ◄── relay ◄────┘  (tool calls)
   └──── streamed tool_calls ──────────────┘
```

- One long-lived `agy acp` process serves conversations; each conversation has its own ACP session, which sends only new messages per turn when reusable.
- Client tools reach the model as MCP tools; agy's built-in tools are denied by default.
- Large tool results are folded to stay under agy's inline limit while the full text remains readable.
- OpenCode skill and MCP catalogs are shortened before they reach agy, and streams send SSE keep-alives during long turns.

> [!NOTE]
> **ACP mode** (`AGY_PROXY_BACKEND=acp`, recommended) supports Linux, Windows, and macOS (`amd64` and `arm64`). Legacy `print` mode relies on Linux `ss` for tool routing.

To customize response style, set `AGY_PROXY_STYLE` before the bridge starts; empty or whitespace-only
values are ignored. `AGY_PROXY_CAVEMAN=0` disables the style and takes precedence. These settings
change response presentation only, not tool instructions. A plugin-managed bridge inherits
OpenCode's environment; configure a reused bridge in the environment of the service that starts it.
`AGY_PROXY_CAVEMAN=0` works in v0.3.1; `AGY_PROXY_STYLE` requires a build from current source.

Builds from current source use lean ACP by default when `AGY_PROXY_ACP_BUILTINS=deny` (the default)
and `AGY_PROXY_ACP_LEAN` is unset or empty. Lean starts `agy` with a minimal agent in a temporary
directory, disabling customizations and native tools while keeping client instructions and MCP
tools. Set `AGY_PROXY_ACP_LEAN=0` to force standard ACP, or `=1` to force lean. With
`AGY_PROXY_ACP_BUILTINS=allow`, unset or empty `AGY_PROXY_ACP_LEAN` selects standard ACP
automatically; forcing lean with `=1` in that configuration is an error. v0.3.1 packaged binaries
do not include lean; it is available only in builds from current source. The standalone backend
still defaults to `print`; the OpenCode plugin continues to select ACP.

The v0.3.1 plugin launcher downloads the v0.3.1 bridge even if you install the plugin from source.
To try lean, build the bridge with `go install ./cmd/agy-acp-bridge` from a checkout and set
`AGY_ACP_BRIDGE_BIN` to its absolute path in the environment used to start the OpenCode server.
An already-running server does not inherit variables set later in your shell. For a separate
bridge, configure a free plugin `port` or ensure no bridge already exists; see the
[plugin port example](docs/configuration.md#testing-lean-with-the-plugin). `opencode --standalone`
alone does not prevent reuse of an existing bridge on the configured port (8789 by default).

Experimental TOON is off unless `AGY_PROXY_TOON_TOOLS` lists exact comma-separated names of
eligible client tools that return flat JSON tables, for example
`AGY_PROXY_TOON_TOOLS=lookup_records` (fictional name). It applies only to those tools' results
during live ACP requests, not the `print` backend, and is not per model. It requires source that
includes TOON; v0.3.1 does not include it. See [configuration](docs/configuration.md#tool-results)
and [experimental TOON benchmarks](docs/benchmarks.md#experimental-toon-tool-results); cache use
varied across models.

For a project-only install, remove the plugin entry from that project's `opencode.json`.
To uninstall, run `opencode plugin remove` with the same string you installed, for example
`opencode plugin remove "github:Meowty7/agy-acp-bridge#semver:^0.3.1::path:opencode"`. Then
optionally remove the plugin's cached files, unless your standalone bridge uses them:

- binaries under `${AGY_ACP_BRIDGE_CACHE:-${XDG_CACHE_HOME:-~/.cache}/agy-acp-bridge/}` (or
  `%LOCALAPPDATA%\agy-acp-bridge\` on Windows);
- working files under `${XDG_CACHE_HOME:-~/.cache}/agy-proxy/` (or
  `%USERPROFILE%\.cache\agy-proxy\` on Windows). See
  [cache paths and options](docs/configuration.md#npm-launcher).

The plugin's own bridge uses a temporary token and writes no token file. A
`~/.config/agy-proxy/token` file exists only if you also ran the standalone bridge.

## Performance

OpenCode 2.4.5 with the bridge (clean profile, ACP lean, bridge compiled from
`main`) vs. `agy` directly. Both used agy 1.5.25 and `gemini-4-neon-medium`,
with the same prompts and repository snapshot.
OpenCode used a manually configured provider without the plugin; the ACP bridge
was already warm, so this comparison does not measure cold startup.

| Task | Setup | Wall time | Total tokens |
| --- | --- | ---: | ---: |
| Multi-file exploration | OpenCode + bridge (ACP lean) | 55.6 s | 99,285 |
| Multi-file exploration | `agy` CLI | 64.1 s | 249,171 |
| Short edit | OpenCode + bridge (ACP lean) | 22.8 s | 29,266 |
| Short edit | `agy` CLI | 24.2 s | 43,300 |

Each row is the median of three runs; all 12 runs passed every check. Total
tokens include cache reads. See the [benchmark method, token breakdown, and
run-to-run variation](docs/benchmarks.md#clean-profile-baseline). The
[synthetic lean comparison](docs/benchmarks.md#lean-acp-mode) is a separate test.

On Linux x86-64, the Go bridge itself used **about 10 MiB of RAM (RSS)** at
idle after a short reply in a lean ACP build compiled from `35adfda`. See the
[memory measurements](docs/benchmarks.md#memory-footprint) for the separate `agy acp`
process, the comparison with the interactive CLI, and the optional OpenCode plugin.

These benchmarks are reference measurements for the tested setup. Suggestions,
corrections, and independent results are welcome in
[GitHub Issues](https://github.com/Meowty7/agy-acp-bridge/issues).

## Documentation

| Document | Contents |
| --- | --- |
| [docs/configuration.md](docs/configuration.md) | Every environment variable and its default |
| [docs/how-it-works.md](docs/how-it-works.md) | Sessions, tool relay, permission policy, batching, result folding, prompt trimming |
| [docs/benchmarks.md](docs/benchmarks.md) | Measured time and tokens against the plain CLI, with methodology and limits |

## Development

```sh
go vet ./... && go test -race ./...   # offline: a fake agy, loopback listeners, no account needed
node --test opencode/test/launcher.test.js # npm launcher
scripts/release-assets.sh 0.3.1 dist  # platform binaries, SHA256SUMS, npm tarball
```

Pushing a `v*` tag builds the assets and creates a draft release. Review the test results and
attached binaries, checksums, and package tarball before publishing with
`gh release edit <tag> --draft=false`.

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

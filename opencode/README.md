# @meowty7/agy-acp-bridge

OpenCode V2 plugin and standalone launcher for [agy-acp-bridge](https://github.com/Meowty7/agy-acp-bridge)
on Linux, Windows and macOS. Both require the official `agy` CLI on `PATH`, already signed in.

## OpenCode plugin

With Git on `PATH`, install the HTTP plugin without a package manager:

```sh
opencode plugin add "github:Meowty7/agy-acp-bridge#semver:^0.4.0::path:opencode"
```

For direct `agy acp` over stdio, use the
[native provider configuration](https://github.com/Meowty7/agy-acp-bridge/blob/v0.4.0/docs/configuration.md#native-opencode-provider-preview)
instead. It requires Node.js 18+ for tool calls and skips the HTTP binary download.

## Standalone HTTP launcher

The package has no dependencies and no install scripts (pnpm 10 and Bun skip those by default).
The `agy-acp-bridge` command downloads the binary for your architecture from the GitHub release of
the same version on first run, checks it against the release's `SHA256SUMS`, caches it under
`${XDG_CACHE_HOME:-~/.cache}/agy-acp-bridge/<version>/` (under `%LOCALAPPDATA%` on Windows when
`XDG_CACHE_HOME` is unset), and then runs it with your arguments.

```sh
npm  install -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.4.0/meowty7-agy-acp-bridge-0.4.0.tgz
pnpm add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.4.0/meowty7-agy-acp-bridge-0.4.0.tgz
bun  add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.4.0/meowty7-agy-acp-bridge-0.4.0.tgz
```

Run `agy-acp-bridge opencode-config` to print the manual OpenCode V2 HTTP provider block.

| Variable | Use |
| --- | --- |
| `AGY_ACP_BRIDGE_BIN` | Run this binary instead of downloading one. |
| `AGY_ACP_BRIDGE_CACHE` | Cache root. The launcher keeps one subdirectory per package version inside it. |
| `AGY_ACP_BRIDGE_DOWNLOAD_BASE` | Mirror holding the binaries and `SHA256SUMS`. |

Run the launcher and plugin tests with `npm test` from this directory.

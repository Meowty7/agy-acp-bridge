# @meowty7/agy-acp-bridge

npm, pnpm and Bun launcher for [agy-acp-bridge](https://github.com/Meowty7/agy-acp-bridge) on
Linux, Windows, and macOS.

The package has no dependencies and no install scripts (pnpm 10 and Bun skip those by default).
The `agy-acp-bridge` command downloads the binary for your architecture from the GitHub release of
the same version on first run, checks it against the release's `SHA256SUMS`, caches it under
`${XDG_CACHE_HOME:-~/.cache}/agy-acp-bridge/<version>/` (under `%LOCALAPPDATA%` on Windows when
`XDG_CACHE_HOME` is unset), and then runs it with your arguments.

```sh
npm  install -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.3/meowty7-agy-acp-bridge-0.3.3.tgz
pnpm add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.3/meowty7-agy-acp-bridge-0.3.3.tgz
bun  add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.3/meowty7-agy-acp-bridge-0.3.3.tgz
```

Run `agy-acp-bridge opencode-config` to print the OpenCode V2 provider block. To use this
folder as an OpenCode V2 plugin instead, run
`opencode plugin add "github:Meowty7/agy-acp-bridge#semver:^0.3.3::path:opencode"`; no package
manager is needed. See
[Quick start with OpenCode](https://github.com/Meowty7/agy-acp-bridge#quick-start-with-opencode).

| Variable | Use |
| --- | --- |
| `AGY_ACP_BRIDGE_BIN` | Run this binary instead of downloading one. |
| `AGY_ACP_BRIDGE_CACHE` | Cache root. The launcher keeps one subdirectory per package version inside it. |
| `AGY_ACP_BRIDGE_DOWNLOAD_BASE` | Mirror holding the binaries and `SHA256SUMS`. |

Tests: `node --test test/launcher.test.js` (or `bun test test/launcher.test.js`).

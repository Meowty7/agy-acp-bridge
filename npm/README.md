# @meowty7/agy-acp-bridge

npm, pnpm and Bun launcher for [agy-acp-bridge](https://github.com/Meowty7/agy-acp-bridge) on
Linux, Windows, and macOS.

The package has no dependencies and no install scripts (pnpm 10 and Bun skip those by default).
The `agy-acp-bridge` command downloads the binary for your architecture from the GitHub release of
the same version on first run, checks it against the release's `SHA256SUMS`, caches it under
`${XDG_CACHE_HOME:-~/.cache}/agy-acp-bridge/<version>/` (under `%LOCALAPPDATA%` on Windows when
`XDG_CACHE_HOME` is unset), and then runs it with your arguments.

```sh
npm  install -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.0/meowty7-agy-acp-bridge-0.3.0.tgz
pnpm add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.0/meowty7-agy-acp-bridge-0.3.0.tgz
bun  add     -g https://github.com/Meowty7/agy-acp-bridge/releases/download/v0.3.0/meowty7-agy-acp-bridge-0.3.0.tgz
```

Run `agy-acp-bridge opencode-config` to print the OpenCode V2 provider block, or add
`github:Meowty7/agy-acp-bridge#v0.3.0::path:npm` to `plugins` in `opencode.json`.
See [OpenCode setup](https://github.com/Meowty7/agy-acp-bridge#opencode) for details.

| Variable | Use |
| --- | --- |
| `AGY_ACP_BRIDGE_BIN` | Run this binary instead of downloading one. |
| `AGY_ACP_BRIDGE_CACHE` | Cache directory. |
| `AGY_ACP_BRIDGE_DOWNLOAD_BASE` | Mirror holding the binaries and `SHA256SUMS`. |

Tests: `node --test test/launcher.test.js` (or `bun test test/launcher.test.js`).

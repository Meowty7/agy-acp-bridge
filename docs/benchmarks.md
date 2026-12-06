# Benchmarks

These results are a reference for the setups described below. Suggestions,
corrections, and independent results are welcome in
[GitHub Issues](https://github.com/Meowty7/agy-acp-bridge/issues). If you share
results, include your platform, software versions, and how you ran the test.

## Lean ACP mode

We compared the same bridge binary, built from `baed0fc`, on Linux x86-64 with
OpenCode 2.4.5, agy 1.5.25, and Gemini 4 Neon Medium. The OpenCode plugin managed
the bridge. Each execution used a fresh synthetic profile and workspace. No
external MCP servers were configured; normal OpenCode tools remained available.
The only relevant change in this historical comparison was `AGY_PROXY_ACP_LEAN`
unset (standard) versus `1` (lean), measured at `baed0fc`. To reproduce it with
current source, first [build and select that binary for the plugin](configuration.md#testing-lean-with-the-plugin),
then use `AGY_PROXY_ACP_LEAN=0` for standard and `=1` for lean.

We alternated the order across three rounds: standard/lean, lean/standard, then
standard/lean. Each mode completed all nine checks, with no tool errors. Each
round had three turns: remember a code for later and return an exact marker
without tools; read and edit only the second line of a two-line file, verifying
the first line was unchanged; then recall the code, first line, and an
instruction available only to OpenCode.

The table shows medians across the three rounds; values in parentheses are ranges.

| Mode | Total tokens | Input, uncached | Cache reads | Output | Wall time |
| --- | ---: | ---: | ---: | ---: | ---: |
| Standard | 78,422 (78,244–78,519) | 24,256 | 53,642 | 504 | 22.22 s (18.09–23.38) |
| Lean | 30,272 (29,995–30,329) | 14,557 | 15,258 | 457 | 17.07 s (16.96–19.41) |

Lean processed 61% fewer tokens and used 40% less uncached input. The time
ranges overlap, so a short task is not a promise of faster execution. Wall time
is the sum of three CLI calls, including agy's lazy startup, and excludes the
initial OpenCode server startup.

We grouped agy's raw session/prompt usage by the task's ACP session and excluded
auxiliary calls, including title generation. These figures are not account
quota. Median components may not sum to the median total. In current source,
lean is the default when `AGY_PROXY_ACP_BUILTINS=deny`; it does not support
`AGY_PROXY_ACP_BUILTINS=allow`.

## Clean-profile baseline

These exploration and short-edit measurements predate lean; they do not describe
the lean ACP default.

Measured with OpenCode 2.4.5 and agy 1.5.25 in both arms, using
`gemini-4-neon-medium`. The OpenCode side ran standalone with a fresh home and
XDG directories for each run. Only the bridge provider was configured. We used
the same prompts and the same repository snapshot in both arms, with project
skills, MCP configuration, plugins, and extra instruction files removed.

A local request capture verified that OpenCode supplied two built-in skills,
zero external MCP servers, and 12 built-in tool schemas. The bridge reused a
running `agy acp` process; the CLI started a new process for each run. Wall time
includes client startup, model calls, and tool execution. Each row is the median
of three runs, alternating arms within each task.

| Task | Setup | Wall time | Model calls | Input, uncached | Cache reads | Output | Total tokens | Checks |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| Exploration | OpenCode + bridge | 57.4 s | 6 | 41.0k | 134.8k | 4.0k | 180.1k | 7/7 ×3 |
| Exploration | `agy` CLI | 72.8 s | 10 | 42.1k | 192.9k | 4.9k | 239.9k | 7/7 ×3 |
| Short edit | OpenCode + bridge | 22.8 s | 4 | 23.4k | 43.6k | 1.3k | 68.3k | 4/4 ×3 |
| Short edit | `agy` CLI | 20.8 s | 4 | 10.2k | 32.5k | 1.1k | 43.9k | 4/4 ×3 |

The exploration medians favored the bridge by 21% in time and 25% in tokens,
mostly from fewer reads of cached tokens. The time ranges overlap (47.2–61.3 s
versus 57.8–75.8 s). The CLI used 36% fewer tokens on the short edit; its times
also overlap with the bridge (18.2–20.8 s versus 20.4–22.9 s).

### How tokens were counted

For the bridge we used agy's completed-turn usage log; for the CLI we used its
JSON usage fields. Total tokens are the median of each run's uncached input,
cache reads, and output added together. The median total can differ from the
sum of the component medians. The bridge's HTTP `usage` reports current context
occupancy and estimates the cached share. It is not used for these totals.
Neither context size nor recorded tokens measures account quota.

## Memory footprint

This separate test used the v0.3.0 Linux x86-64 bridge binary and agy 1.5.25
on the same machine. Both `agy` in a terminal and the bridge with `agy acp`
answered the same short prompt using `gemini-4-neon-medium`, with no tool
calls. The terminal emulator and the HTTP client were outside the measured
process trees. The bridge arm did not run OpenCode.

We sampled `/proc/<pid>/smaps_rollup` for each process and its descendants
about every 250 ms. PSS (proportional set size) divides shared memory among
the processes using it, so it is useful for comparing process-tree totals.
RSS (resident set size) describes an individual process here. The idle
window was 4 to 9 seconds after the reply.

| Setup | `agy` idle RSS | Go bridge idle RSS | Tree idle PSS | Tree sampled peak PSS |
| --- | ---: | ---: | ---: | ---: |
| `agy` interactive | 301.3 MiB | n/a | 288.4 MiB | 349.8 MiB |
| Go bridge + `agy acp` | 258.9 MiB | 8.4 MiB | 254.5 MiB | 254.5 MiB |

Values are medians from three runs per setup. Idle tree PSS ranged from
287.5 to 291.0 MiB for `agy` interactive and from 253.3 to 262.9 MiB for
the bridge with `agy acp`. The Go bridge's idle RSS ranged from 8.4 to
8.6 MiB.

The plugin measurement used OpenCode 2.4.5 in a separate test: load the
model catalog in a fresh server profile with and without the plugin, then
sample in the same idle window. The plugin runs inside OpenCode and starts
a separate Go bridge. This test makes no model requests, so it does not
start `agy acp`.

| OpenCode setup | OpenCode process idle PSS | Go bridge idle RSS | Tree idle PSS |
| --- | ---: | ---: | ---: |
| Without the plugin | 246.5 MiB | n/a | 246.5 MiB |
| With the plugin and managed bridge | 327.8 MiB | 7.8 MiB | 335.7 MiB |

These are medians of three runs per setup. The total difference varied from
12.3 to 89.2 MiB across paired runs. The managed bridge stayed between
7.8 and 8.0 MiB RSS; most of the variation came from the OpenCode process.
The comparison measures the whole setup and does not isolate the plugin's
JavaScript heap. A full TypeScript port of the bridge was not tested.

## Historical method

These earlier measurements used agy 1.5.24, `gemini-4-neon-medium`, and OpenCode
2.4.x on the same Linux workstation. OpenCode inherited a personalized profile.

Two setups ran the same tasks with the same model and the same prompt, word for word:

- **A, bridge**: `opencode run` with the bridge in ACP mode on port 8789. Before prompt
  trimming, the prompt included 62 skill descriptions and instructions for eight MCP servers.
- **B, CLI**: `agy -p <prompt> --output-format json --dangerously-skip-permissions`,
  with Antigravity's own tools and instructions.

Every run used a fresh `git worktree` of the same repository (a private Astro website, about 700
files), in alternating order (A B B A A B …). Answers were checked against known results.

| Task | Prompt in short | Check |
| --- | --- | --- |
| T1, exploration | Explain how a customer reaches and submits a returns form; cite `path:line` for four facts | 7 facts found by pattern |
| T2, short edit | Add a redirect page and a sitemap exclusion, run one test file | new file, edit placed right, no other file changed, test passes |

Tokens are input + cached input + output, summed per run (for A from the bridge's usage log, for B
from the CLI's JSON). The tables show the median of three runs per cell.

## Results

| Task | Setup | Time | Tokens | Model calls | Score |
| --- | --- | ---: | ---: | ---: | --- |
| T1 exploration | A, bridge | **68.6 s** (62–78) | **221k** (214–282k) | 5 | 7/7 ×3 |
| T1 exploration | B, CLI | 98.9 s (86–106) | 328k (191–364k) | 10 | 7/7 ×3 |
| T2 short edit, before prompt trimming | A, bridge | 32.7 s | 130k | 4 | 4/4 ×3 |
| T2 short edit, original comparison | B, CLI | 32.3 s | 48k | 4 | 4/4 ×3 |
| T2 short edit, with prompt trimming | A, bridge | 29.4 s | 83k | 4 | 4/4 ×3 |
| T2 short edit, repeat comparison | B, CLI | 28.0 s (23–35) | **48k** | 4 | 4/4 ×3 |

- **T1:** the bridge was faster in every run. The model issued about four tool calls per model call,
  so it needed half as many model calls. Fresh (uncached) input was about the same (54k vs 51k);
  the token difference is cached input re-read by the extra calls. Token ranges overlap, so the
  token saving is likely but not proven. T1 was measured before prompt trimming.
- **T2:** time is a tie within run-to-run noise. The bridge still spends more tokens: OpenCode's
  tool schemas, Code Mode catalog and instructions add a fixed amount to every model call, and a
  four-call task cannot amortize it. Prompt trimming cut T2 tokens by 36%.
- How cached tokens count against Antigravity quota is not published, so token totals are not
  quota percentages.

### Where the fixed cost came from

From the first prompt agy stored for a T2 run (bytes ÷ 4 ≈ tokens):

| Part | Size | ≈ Tokens |
| --- | ---: | ---: |
| agy's own base prompt and tools (also paid by the CLI) | — | 10,000 |
| OpenCode skills list | 27.3 KB | 6,800 → trimmed |
| OpenCode MCP server instructions | 19.7 KB | 4,900 → trimmed |
| Code Mode tool catalog | 8.0 KB | 2,000 |
| Schemas of 13 OpenCode tools | 12.2 KB | 3,000 |
| Other instructions, environment, bridge policy | ~10 KB | 2,500 |

### Parallel calls

A smoke test asked the model to read three files in one step. It did, in one model call, but agy
1.5.24 requested permission for each MCP call only after the previous one returned (about 200 ms
apart), so the three reads reached the client one by one. The saving comes from fewer model calls,
not from parallel tool execution.

## What the historical results suggest

| Situation | Choice | Basis |
| --- | --- | --- |
| Exploration, many tool calls, inside OpenCode | this bridge | measured: −31% time |
| Short edits, scripts, CI | `agy -p` | measured: ~40% fewer tokens, same time |

## Limits

The time and token benchmark covers one model, one repository, two tasks,
and three runs per cell. The personalized exploration was not repeated after
prompt trimming. We did not measure time to first token or CPU. The separate
memory test does not cover tool-heavy sessions or compare against other bridges.

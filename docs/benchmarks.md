# Benchmarks

These results are a reference for the setups described below. Suggestions,
corrections, and independent results are welcome in
[GitHub Issues](https://github.com/Meowty7/agy-acp-bridge/issues). If you share
results, include your platform, software versions, and how you ran the test.

## Clean-profile baseline

This comparison measures OpenCode 2.4.5 + the bridge in ACP lean mode against
the `agy` CLI directly, on Linux x86-64 with agy 1.5.25 and
`gemini-4-neon-medium`. The bridge was compiled from `main` at `35adfda`; OpenCode ran with
`--standalone` and a manually configured provider. No project plugins or skills
or external MCP servers were configured. Each client execution used fresh HOME
and XDG directories. The same private repository snapshot, prompts, and tasks
were used in both arms: read-only exploration, then a two-file edit and test.

We alternated arms over three rounds per task. The bridge's ACP service was
prewarmed and isolated; direct CLI runs restarted `agy` each time. Timing
includes client startup, model calls, and tools, but excludes initial bridge or
agy ACP startup and external checks. For the bridge, counts come from agy's
completed-turn usage log; for the CLI, they come from its direct JSON usage
fields. Total tokens are uncached input + cache reads + output, summed per run
before taking the median; component medians need not sum to the total median.
HTTP `usage`/context occupancy is not used, and these token counts are not quota
measurements. All checks passed in 12/12 executions.

| Task | Setup | Wall time, median [range] | Input, uncached, median | Cache reads, median | Output, median | Total tokens, median [range] | Model calls, median | Checks |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| Exploration | OpenCode + bridge (ACP lean) | 55.554 s [47.027, 59.323] | 30,405 | 63,769 | 4,367 | 99,285 [90,651, 135,585] | 5 | 7/7 ×3 |
| Exploration | `agy` CLI | 64.115 s [62.046, 65.034] | 40,965 | 203,504 | 4,702 | 249,171 [211,264, 266,574] | 9 | 7/7 ×3 |
| Short edit | OpenCode + bridge (ACP lean) | 22.789 s [19.254, 25.323] | 13,533 | 14,535 | 1,198 | 29,266 [29,049, 36,705] | 4 | 4/4 ×3 |
| Short edit | `agy` CLI | 24.224 s [20.329, 24.597] | 17,365 | 25,008 | 975 | 43,300 [43,209, 43,473] | 4 | 4/4 ×3 |

Against the CLI in this test, OpenCode + bridge used 60% fewer tokens in
exploration and 32% fewer in editing. Exploration's median time was 13% lower
and the observed ranges did not overlap; editing times overlapped. These are
results for this setup, not a general performance guarantee.

## Earlier clean-profile results (standard ACP)

These earlier results cover the same exploration and short-edit tasks, but a
different cohort and isolation setup: they predate lean, the bridge process was
shared, and the CLI used its usual profile. The older profile and bridge reuse
mean inter-campaign differences cannot be attributed to lean alone.

Measured with OpenCode 2.4.5 and agy 1.5.25 in both arms, using
`gemini-4-neon-medium`. OpenCode used a fresh home and XDG directories; only the
bridge provider was configured. The bridge reused a running `agy acp` process,
while the CLI started a new process for each run. Each row is the median of
three alternating runs; ranges are shown where recorded.

| Task | Setup | Wall time | Model calls | Input, uncached | Cache reads | Output | Total tokens | Checks |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| Exploration | OpenCode + bridge | 57.4 s (47.2–61.3) | 6 | 41.0k | 134.8k | 4.0k | 180.1k | 7/7 ×3 |
| Exploration | `agy` CLI | 72.8 s (57.8–75.8) | 10 | 42.1k | 192.9k | 4.9k | 239.9k | 7/7 ×3 |
| Short edit | OpenCode + bridge | 22.8 s (20.4–22.9) | 4 | 23.4k | 43.6k | 1.3k | 68.3k | 4/4 ×3 |
| Short edit | `agy` CLI | 20.8 s (18.2–20.8) | 4 | 10.2k | 32.5k | 1.1k | 43.9k | 4/4 ×3 |

The exploration time ranges overlapped; the CLI used 36% fewer tokens on the
short edit, whose time ranges also overlapped.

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

This synthetic standard-versus-lean comparison is separate from the
OpenCode-versus-CLI baseline above. Lean processed 61% fewer tokens and used
40% less uncached input. The time ranges overlap, so a short task is not a
promise of faster execution. Wall time is the sum of three CLI calls, including
agy's lazy startup, and excludes the initial OpenCode server startup.

We grouped agy's raw session/prompt usage by the task's ACP session and excluded
auxiliary calls, including title generation. These figures are not account
quota. Median components may not sum to the median total. In current source,
lean is the default when `AGY_PROXY_ACP_BUILTINS=deny`; it does not support
`AGY_PROXY_ACP_BUILTINS=allow`.

## Experimental TOON tool results

A local Linux x86-64 test used agy 1.5.25, Gemini 4 Neon Medium, a direct
OpenAI-compatible streaming HTTP client, and the Go bridge in ACP lean mode.
Each execution started and separately prewarmed the same bridge binary. In each
paired run, the tool returned the same compact JSON array of 57 synthetic
records with five scalar fields. Three rounds alternated `AGY_PROXY_TOON_TOOLS`
unset and `AGY_PROXY_TOON_TOOLS=lookup_records`, and confirmed the
representation agy actually received; no plugin was used for measurement.
Both modes answered correctly in 3/3 runs, checking
two conditions, the matching last ID, and the last record's description.

| Mode | Total tokens, median | Input, uncached, median | Cache reads, median | Output, median | Wall time, median (range) |
| --- | ---: | ---: | ---: | ---: | ---: |
| Compact JSON | 9,651 | 5,295 | 2,814 | 1,572 | 14.721 s (12.650–32.324) |
| TOON | 8,809 | 6,515 | 764 | 1,637 | 18.643 s (15.127–19.514) |

Totals are from the actual ACP usage record at turn completion. Total tokens
were 8.7% lower with TOON, while uncached input was 23% higher. Time ranges
overlap, so no latency benefit is established; token counts are not quota
measurements. Total includes cache reads, and component medians need not sum to
the total median. Wall time covers the initial streaming request, synthetic
tool call, and conclusion, but not prewarming. This single tabular task does not
estimate general savings; the option is not enabled unless tool names are
configured.

### Additional model checks

With the same binary on Linux and agy 1.5.25, we repeated the 57-record task
for Sonnet 5.5 Low and Hydrogen Low. Per model, two pairs alternated JSON/TOON;
each pair used a first query and an identical repeat in new sessions. A JSON/JSON
control had two executions per model, for 10 runs total per model across A/B
and control. The medians below use repeats only; all answers had the correct
values.

| Model | Uncached input, JSON → TOON | Cache reads, JSON → TOON | Total, JSON → TOON |
| --- | ---: | ---: | ---: |
| Sonnet 5.5 Low | 8,502 → 5,686.5 (−33%) | 5,066 → 5,070 | 13,796 → 10,956 |
| Hydrogen Low | 5,814.5 → 6,938.5 (+19%) | 3,370 → 1,316 | 9,873.5 → 8,578 |

In whole-response checks requiring JSON without prose, Sonnet produced valid
output in 2/4 JSON runs and 0/4 TOON runs; its JSON/JSON control passed 1/2.
Hydrogen passed 10/10, including its control. The results differ by model and
format check; they do not establish general token, latency, or quota benefits,
or support changing the default.

## Memory footprint

This separate Linux x86-64 test used the bridge built from `35adfda` (lean by
default), agy 1.5.25, and `gemini-4-neon-medium`. The interactive `agy` CLI and
the isolated ACP bridge answered the same short prompt, with no tool calls.
Only each command's process tree was measured; there was no OpenCode.

We sampled `/proc/<pid>/smaps_rollup` for each process and its descendants
about every 250 ms. PSS (proportional set size) divides shared memory among
the processes using it, so it is useful for comparing process-tree totals.
RSS (resident set size) describes an individual process here. The idle
window was 4 to 9 seconds after the reply.

| Setup | `agy` idle RSS | Go bridge idle RSS | Tree idle PSS | Tree sampled peak PSS |
| --- | ---: | ---: | ---: | ---: |
| `agy` interactive | 297.2 MiB | n/a | 231.0 MiB | 266.2 MiB |
| Go bridge + lean `agy acp` | 259.9 MiB | 10.4 MiB | 200.9 MiB | 200.9 MiB |

Values are medians from three runs per setup. Idle tree PSS ranged from 159.3
to 231.9 MiB for `agy` interactive and from 200.9 to
220.4 MiB for the bridge with lean `agy acp`. The Go bridge's idle RSS ranged
from 10.2 to 10.5 MiB. The PSS ranges overlap, so this test does not establish a
general memory saving.

The earlier v0.3.0 test used standard ACP and measured:

| Setup | `agy` idle RSS | Go bridge idle RSS | Tree idle PSS | Tree sampled peak PSS |
| --- | ---: | ---: | ---: | ---: |
| `agy` interactive | 301.3 MiB | n/a | 288.4 MiB | 349.8 MiB |
| Go bridge + `agy acp` | 258.9 MiB | 8.4 MiB | 254.5 MiB | 254.5 MiB |

Its idle PSS ranges were 287.5–291.0 MiB (`agy` interactive) and 253.3–262.9 MiB
(bridge + `agy acp`); Go bridge RSS ranged 8.4–8.6 MiB. PSS depends on the
environment, so inter-campaign differences should not be attributed to lean alone.

The OpenCode startup/catalog test used OpenCode 2.4.5 in a fresh profile, with
and without the plugin. With the plugin, it used the checkout and bridge built
from `35adfda`. The catalog showed eight Antigravity models with the plugin and
none without it. No model requests were made, so `agy acp` did not start.
Configurations were run three times each, in alternating order.

| OpenCode setup | OpenCode process idle PSS | Go bridge idle RSS | Tree idle PSS |
| --- | ---: | ---: | ---: |
| Without the plugin | 344.4 MiB | n/a | 344.4 MiB |
| With the plugin and managed bridge | 346.8 MiB | 9.8 MiB | 354.9 MiB |

These are medians of three runs per setup. The paired tree PSS difference
ranged from 7.2 to 82.5 MiB. The managed bridge stayed between 9.8 and
10.1 MiB RSS; most variation came from the OpenCode process. This measures the
whole setup, does not isolate the plugin's JavaScript heap, and did not test a
full TypeScript port of the bridge.

For reference, the earlier OpenCode 2.4.5 measurement reported tree idle PSS of
246.5 MiB without the plugin and 335.7 MiB with it (Go bridge RSS 7.8 MiB).
These are separate measurements and should not be compared as a version-to-version
change without accounting for their different environments.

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

## Results (historical campaign)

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

## Historical recommendation (limited to that campaign)

| Situation | Choice | Basis |
| --- | --- | --- |
| Exploration, many tool calls, inside OpenCode | this bridge | measured: −31% time |
| Short edits, scripts, CI | `agy -p` | measured: ~40% fewer tokens, same time |

## Limits

The time and token benchmark covers one model, one repository, two tasks,
and three runs per cell. The personalized exploration was not repeated after
prompt trimming. We did not measure time to first token or CPU. The separate
memory test does not cover tool-heavy sessions or compare against other bridges.

# Benchmarks

Measured in December 2026 with agy 1.5.24, model `gemini-4-neon-medium`, OpenCode 2.4.x, on one
Linux workstation.

## Method

Two setups ran the same tasks with the same model and the same prompt, word for word:

- **A, bridge**: `opencode run` with the bridge in ACP mode on port 8789.
- **B, CLI**: `agy -p <prompt> --output-format json --dangerously-skip-permissions`.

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

## Other projects

Tested offline against a fake `agy` (no model, so no time or token numbers):

| Project | What was checked | Result |
| --- | --- | --- |
| [shumengya/antigravity-acp-proxy](https://github.com/shumengya/antigravity-acp-proxy) (Go) | Its `run_tools_in_parallel` tool | One MCP call became three `tool_calls` in one HTTP response; the three results came back in order in one MCP reply. Unit tests pass. |
| [system1970/opencode-antigravity-acp](https://github.com/system1970/opencode-antigravity-acp) (OpenCode plugin) | Pure ACP and Code Mode with OpenCode 2.4.5 | Pure ACP sent no MCP servers, Code Mode one; neither sent OpenCode's system prompt; the prompt reached agy unchanged. 68 tests pass. |

Pure ACP should cost about what the CLI costs, since it sends neither OpenCode's prompt nor its
tools; an explicit batch tool cuts client round trips. Neither has been measured with a real model.

## Which to use

| Situation | Choice | Basis |
| --- | --- | --- |
| Exploration, many tool calls, inside OpenCode | this bridge | measured: −31% time |
| Short edits, scripts, CI | `agy -p` | measured: ~40% fewer tokens, same time |
| OpenCode UI at CLI cost | a Pure ACP plugin | design only, not measured |

## Limits

One model, one repository, two tasks, three runs per cell. T1 was not repeated after prompt
trimming. One idle snapshot after about a day of use showed roughly 9 MB RSS for the bridge,
149 MB for the shared `agy acp` process and 14 relay processes. Memory was not compared with the
other projects.

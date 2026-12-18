"use strict";

const assert = require("node:assert/strict");
const { test } = require("node:test");
const native = import("../plugin/native/prompt.mjs");

function read(id, text, path = "file.ts", offset = 1) {
  const tool = { toolName: "read", toolCallId: id };
  return [
    { role: "assistant", content: [{ type: "tool-call", ...tool, input: { path, offset } }] },
    { role: "tool", content: [{ type: "tool-result", ...tool, output: { type: "text", value: text } }] },
  ];
}

async function render(messages, compact = true) {
  const { prompts } = await native;
  const metrics = compact ? { repeatedLines: 0, savedBytes: 0 } : undefined;
  const text = prompts(messages, metrics).flat().map((p) => p.text).join("");
  return { text, metrics };
}

const one = `1: ${"a".repeat(80)}`;
const two = `2: ${"🍎".repeat(40)}`;
const three = `3: ${"b".repeat(100)}`;

test("OpenCode read headers and truncation notices survive partial overlap", async () => {
  const history = [...read("a", `Read file file.ts, lines 1-2\n${one}\n${two}\n[Output truncated. Continue reading with offset: 3]`),
    ...read("b", `Read file file.ts, lines 2-3\n${two}\n${three}`, "file.ts", 2)];
  const { text, metrics } = await render(history);
  assert.equal(metrics.repeatedLines, 1);
  assert.ok(text.includes(history[1].content[0].output.value));
  assert.ok(text.includes(`Read file file.ts, lines 2-3\n[lines 2-2 unchanged from earlier read]\n${three}`));
});

test("a summary keeps new lines, edits and notices beside repeated ranges", async () => {
  const history = [...read("a", `${one}\n${two}\n${three}`),
    ...read("b", `${one}\n${two}\n3: edited\n4: tail\n[truncated]`)];
  const original = await render(history, false);
  const { text, metrics } = await render(history);
  assert.ok(text.includes(`${one}\n${two}\n${three}`));
  assert.match(text, /\[lines 1-2 unchanged from earlier read\]\n3: edited\n4: tail\n\[truncated\]/);
  assert.equal(metrics.repeatedLines, 2);
  assert.equal(metrics.savedBytes, Buffer.byteLength(original.text) - Buffer.byteLength(text));
  assert.ok(metrics.savedBytes > 150);
});

test("only matching read calls and successful numbered text contribute to a summary", async () => {
  const first = read("a", one);
  for (const change of [
    (call) => { call.input.path = "other.ts"; },
    (call) => { call.input = {}; },
    (call, result) => { call.toolName = result.toolName = "grep"; },
    (call) => { call.toolCallId = "unmatched"; },
    (_, result) => { result.output.type = "error-text"; },
    (_, result) => { result.output.value = `header\n${one}`; },
    (_, result) => { result.output.value = `Read file file.ts, lines 2-4\n${one}`; },
    (_, result) => { result.output.value = `1: changed\n${one}`; },
    (_, result) => { result.output.value = `1: changed\n${three}`; },
    (_, result) => { result.output.value = one.replace("1:", "10:"); },
    (_, result) => { result.output = { type: "content", value: [
      { type: "text", text: one }, { type: "image-data", mediaType: "image/png", data: "AQ==" },
    ] }; },
  ]) {
    const next = read("b", one);
    change(next[0].content[0], next[1].content[0]);
    const history = [...first, ...next];
    assert.equal((await render(history)).text, (await render(history, false)).text);
  }
});

test("summaries track the latest version, isolate requests and never expand short repeats", async () => {
  const text = `${one}\n2: x`;
  const history = [...read("a", text), ...read("b", `1: new\n2: x`), ...read("c", text)];
  const result = await render(history);
  assert.equal(result.text, (await render(history, false)).text);
  assert.deepEqual(result.metrics, { repeatedLines: 2, savedBytes: 0 });
  assert.equal((await render(read("d", text))).metrics.savedBytes, 0);
});

test("a single text content block with a stringified read input can share a range", async () => {
  const second = read("b", two, "file.ts", 2);
  second[0].content[0].input = JSON.stringify({ filePath: "file.ts", offset: 2 });
  second[1].content[0].output = { type: "content", value: [{ type: "text", text: two }] };
  const { text, metrics } = await render([...read("a", `${one}\n${two}`), ...second]);
  assert.equal(text.split(two).length, 2);
  assert.equal(metrics.repeatedLines, 1);
});

test("opt-in read guidance follows the available tools on primary requests only", async () => {
  const { request } = await native;
  const options = { prompt: [{ role: "system", content: "keep" }], headers: { "x-agy-session-id": "local" },
    tools: [{ type: "function", name: "read" }] };
  assert.equal(request("model", options).system, "keep");
  const config = { nativeCompactReads: true };
  const guided = request("model", options, config);
  assert.match(guided.system, /^keep[\s\S]*overlap/);
  assert.doesNotMatch(guided.system, /grep/);
  options.tools.push({ type: "function", name: "grep" });
  assert.match(request("model", options, config).system, /look-around/);
  options.headers["x-agy-request-kind"] = "compaction";
  assert.equal(request("model", options, config).system, "keep");
});

test("the native summary model overrides the primary effort only for explicit compaction", async () => {
  const { request } = await native;
  const config = { nativeCompactionModel: "gemini-4-hydrogen-low" };
  for (const kind of ["primary", "title", "generate", "compaction"]) {
    const options = { prompt: [], headers: { "x-agy-effort": "high", "x-agy-request-kind": kind } };
    assert.equal(request("gemini-4-neon-medium", options).modelId, "gemini-4-neon-high");
    assert.equal(request("gemini-4-neon-medium", options, config).modelId,
      kind === "compaction" ? config.nativeCompactionModel : "gemini-4-neon-high");
  }
});

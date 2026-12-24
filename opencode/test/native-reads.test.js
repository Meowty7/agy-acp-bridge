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

test("binary history compares the actual image bytes across V3 representations", async () => {
  const { digest } = await native;
  const image = (data) => [{ role: "user", content: [{ type: "file", mediaType: "image/png", data }] }];
  const bytes = new Uint8Array([0, 1, 2, 3]).subarray(1, 3);
  const expected = digest(image("AQI="));
  assert.equal(digest(image(bytes)), expected);
  assert.equal(digest(image(Buffer.from(bytes))), expected);
  bytes[1] = 3;
  assert.notEqual(digest(image(bytes)), expected);
});

test("JSON null is preserved in tool results and history", async () => {
  const { digest, lastResult, toolResult } = await native;
  const messages = read("a", "");
  messages[1].content[0].output = { type: "json", value: null };
  const call = { ...messages[0].content[0], input: JSON.stringify(messages[0].content[0].input) };
  const result = toolResult(messages, lastResult(messages), call, { length: 0, history: digest([]) });
  assert.deepEqual(result, { isError: false, content: [{ type: "text", text: "null" }] });
  assert.match((await render(messages)).text, /read:\nnull$/);
});

test("serialized tool arguments render once", async () => {
  const messages = read("a", "ok");
  const part = messages[0].content[0];
  const original = await render(messages);
  part.input = JSON.stringify(part.input);
  assert.deepEqual(await render(messages), original);
});

test("serialized tool arguments compare by value", async () => {
  const { digest, lastResult, toolResult } = await native;
  const messages = read("a", "ok");
  const previous = { length: 0, history: digest([]) };
  const part = messages[0].content[0];
  const call = { ...part, input: JSON.stringify(part.input) };
  part.input = '{ "offset": 1, "path": "file.ts" }';
  assert.equal(toolResult(messages, lastResult(messages), call, previous).isError, false);
  for (const value of ['{"offset":2,"path":"file.ts"}', '{']) {
    part.input = value;
    assert.throws(() => toolResult(messages, lastResult(messages), call, previous), /409/);
  }
});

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
  assert.equal(request("model", options).readRules, "");
  const config = { nativeCompactReads: true };
  const guided = request("model", options, config);
  // The plugin compares only OpenCode's own text when the system prompt changes.
  assert.equal(guided.system, "keep");
  assert.match(guided.readRules, /overlap/);
  assert.doesNotMatch(guided.readRules, /grep/);
  options.tools.push({ type: "function", name: "grep" });
  assert.match(request("model", options, config).readRules, /look-around/);
  options.headers["x-agy-request-kind"] = "compaction";
  assert.equal(request("model", options, config).readRules, "");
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

async function live(mode = "adaptive") {
  const { LiveReads } = await import("../plugin/native/reads.mjs");
  const tracker = new LiveReads(mode);
  function send(text, { path = "test.ts", offset = 1, name = "read", error = false,
    extra = [], known, now } = {}) {
    const call = { toolName: name, input: JSON.stringify({ path, offset }) };
    const result = { content: [{ type: "text", text }, ...extra], isError: error };
    const original = structuredClone(result);
    const output = tracker.apply(call, result, known, now);
    assert.deepEqual(result, original);
    return output.content[0].text;
  }
  return { tracker, send };
}

test("live read observation measures the same UTF-8 bytes adaptive would save", async () => {
  const history = `${one}\n${two}`;
  const latest = `Read file test.ts, lines 2-3\n${two}\n${three}\n[Output truncated. Continue reading with offset: 4]`;
  const adaptive = await live();
  const observe = await live("observe");
  for (const { send } of [adaptive, observe]) assert.equal(send(history), history);
  assert.equal(observe.send(latest, { offset: 2 }), latest);
  const reduced = adaptive.send(latest, { offset: 2 });
  assert.ok(reduced.includes(`Read file test.ts, lines 2-3\n[lines 2-2 unchanged from earlier read]\n${three}\n[Output truncated.`));
  const saved = Buffer.byteLength(latest) - Buffer.byteLength(reduced);
  assert.ok(saved > 0);
  for (const { tracker, send } of [adaptive, observe]) {
    assert.equal(send(latest, { offset: 2 }), latest);
    assert.equal(tracker.wouldSaveBytes, saved);
  }
  assert.equal(observe.tracker.liveSavedBytes, 0);
  assert.equal(adaptive.tracker.liveSavedBytes, saved);
});

test("live read edits and reversions always include neighboring lines", async () => {
  const { send } = await live();
  const original = [one, two, three, `4: ${"d".repeat(80)}`, `5: ${"e".repeat(80)}`].join("\n");
  const edited = original.replace(three, "3: changed");
  assert.equal(send(original), original);
  const result = send(edited);
  assert.ok(result.includes(`${two}\n3: changed\n4: `));
  assert.ok(!result.includes(one));
  assert.ok(send(original).includes(`${two}\n${three}\n4: `));
});

test("overlapping lines count once towards the live index limit", async () => {
  const { send } = await live();
  const lines = Array.from({ length: 4097 }, (_, i) => `${i + 1}: x`).join("\n");
  assert.equal(send(lines), lines);
  assert.equal(send(lines), "[lines 1-4097 unchanged from earlier read]");
  assert.equal(send(lines), lines);
});

test("short matches left visible do not force restoration of a different range", async () => {
  const { send } = await live();
  const tail = `4: ${"d".repeat(80)}\n5: x`;
  const original = [one, two, three, tail].join("\n");
  send(original);
  const edited = send(original.replace(three, "3: changed"));
  assert.ok(edited.endsWith(tail) && !edited.includes(one));
  assert.equal(send(tail, { offset: 4 }), "[lines 4-5 unchanged from earlier read]");
});

test("live read keeps other tools, failures, media, ambiguous and oversized results intact", async () => {
  for (const options of [{ name: "grep" }, { name: "shell" }, { error: true },
    { extra: [{ type: "image", data: "AQ==" }] }, { offset: 2 }]) {
    const { send } = await live();
    assert.equal(send(one, options), one);
    assert.equal(send(one), one);
    assert.equal(send(one, options), one);
  }
  const { send } = await live();
  assert.equal(send(one), one);
  assert.equal(send(one, { path: "other" }), one);
  for (const raw of [`header\n${one}`, `${one}\n${three}`, "1: x", `1: ${"z".repeat(65537)}`]) {
    const { send } = await live();
    assert.equal(send(raw), raw);
    assert.equal(send(raw), raw);
  }
});

test("live read recovery instructions only accompany adaptive read tools", async () => {
  const { request } = await native;
  const options = { prompt: [], headers: { "x-agy-session-id": "local" }, tools: [{ type: "function", name: "read" }] };
  assert.equal(request("model", options, { nativeReadDedup: "observe" }).readRules, "");
  assert.match(request("model", options, { nativeReadDedup: "adaptive" }).readRules, /request the same range again/i);
  options.toolChoice = { type: "none" };
  assert.equal(request("model", options, { nativeReadDedup: "adaptive" }).readRules, "");
});

test("live read falls back to full text after expiry, capacity, context reset or concurrent requests", async () => {
  const { tracker, send } = await live();
  assert.equal(send(one, { now: 0 }), one);
  assert.equal(send(one, { now: 300001 }), one);
  tracker.reset();
  assert.equal(send(one), one);
  const known = tracker.sequence;
  assert.equal(send(two, { offset: 2 }), two);
  assert.equal(send(two, { offset: 2, known }), two);
  for (let i = 0; i < 9; i++) {
    const text = Array.from({ length: 1000 }, (_, j) => `${j + 1}: contents`).join("\n");
    send(text, { path: `file-${i}` });
  }
  assert.equal(send(one), one);
});

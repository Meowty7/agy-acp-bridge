"use strict";

const assert = require("node:assert/strict");
const crypto = require("node:crypto");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { test } = require("node:test");
const { setTimeout: delay } = require("node:timers/promises");

async function fixture(t, env = {}, options = {}) {
  const { createNative } = await import("../plugin/native/index.mjs");
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "native-test-"));
  const trace = path.join(dir, "events");
  fs.writeFileSync(trace, "");
  const sdk = createNative({
    ...options,
    command: process.execPath, args: [path.join(__dirname, "fakes/native-agy.mjs")],
    env: { ...process.env, HOME: dir, XDG_CACHE_HOME: dir, NATIVE_TRACE: trace, ...env },
  });
  t.after(async () => {
    await sdk.close();
    fs.rmSync(dir, { recursive: true, force: true });
  });
  const model = sdk.languageModel("gemini-4-neon-medium");
  const events = () => fs.readFileSync(trace, "utf8").trim().split("\n");
  return { model, events, sdk, dir };
}
const user = (text) => ({ role: "user", content: [{ type: "text", text }] });
const assistant = (text) => ({ role: "assistant", content: [{ type: "text", text }] });
const read = { type: "function", name: "read", description: "Read fixture", inputSchema: { type: "object" } };
function request(prompt, kind = "primary") {
  return { prompt: [{ role: "system", content: "SYSTEM_MARK" }, ...prompt],
    headers: { "x-opencode-session-id": "session-1", "X-Agy-Request-Kind": kind, "X-Agy-Effort": "low" } };
}
async function stream(model, input) {
  const parts = [];
  for await (const part of (await model.doStream(input)).stream) {
    if (part.type === "error") throw part.error;
    parts.push(part);
  }
  return parts;
}
const text = (parts) => parts.filter((p) => p.type === "text-delta").map((p) => p.delta).join("");

function appendResult(req, call, value) {
  req.prompt.push({ role: "assistant", content: [call] }, { role: "tool", content: [{
    type: "tool-result", toolCallId: call.toolCallId, toolName: call.toolName,
    output: { type: "text", value },
  }] });
}

async function waitEvent(events, event) {
  for (let i = 0; i < 200 && !events().includes(event); i++) await delay(10);
  assert.ok(events().includes(event), `missing event: ${event}`);
}

test("native ACP sends instructions once, resumes by matching history, isolates auxiliary turns", async (t) => {
  const { model, events } = await fixture(t);
  assert.equal(model.specificationVersion, "v3");
  const first = await stream(model, request([user("FIRST_TEST")]));
  assert.equal(text(first), "one");
  assert.ok(first.some((p) => p.type === "reasoning-delta"));
  assert.equal(first.at(-1).usage.inputTokens.cacheRead, 100);
  assert.equal(first.at(-1).usage.inputTokens.total, 120);
  const title = await model.doGenerate(request([user("title")], "title"));
  assert.equal(title.content.find((p) => p.type === "text").text, "two");
  const second = await stream(model, request([user("FIRST_TEST"), assistant("one"), user("next")]));
  assert.equal(text(second), "two");
  assert.equal(events().filter((e) => e === "system").length, 2);
  assert.ok(!events().includes("duplicated-system"));
  assert.ok(!events().includes("other"));
  await stream(model, request([user("different branch")]));
  assert.equal(events().filter((e) => e === "system").length, 3);
});

for (const minutes of [undefined, 30]) {
  test(`native idle expiry resets after each reply (${minutes ?? 10} minutes)`, async (t) => {
    const { model, events } = await fixture(t, {}, { nativeIdleMinutes: minutes });
    const timers = [];
    const schedule = globalThis.setTimeout;
    t.mock.method(globalThis, "setTimeout", (fn, ms, ...args) => {
      const timer = schedule(fn, ms, ...args);
      timers.push({ fn, ms });
      return timer;
    });
    const prompt = [user("next")];
    for (let i = 0; i < 2; i++) {
      const answer = text(await stream(model, request(prompt)));
      prompt.push(assistant(answer), user("next"));
      assert.equal(timers.at(-1).ms, (minutes ?? 10) * 60000);
    }
    assert.equal(events().filter((e) => e === "init").length, 1);
    timers.at(-1).fn();
    await stream(model, request(prompt));
    assert.equal(events().filter((e) => e === "init").length, 2);
  });
}

test("tool and schema key order do not restart ACP, but changes to their meaning do", async (t) => {
  const { model, events } = await fixture(t);
  const other = { ...read, name: "list" };
  const req = request([user("FIRST_TEST")]);
  req.tools = [read, { ...other, inputSchema: { type: "object", properties: { a: {}, b: {} } } }];
  assert.equal(text(await stream(model, req)), "one");
  req.prompt.push(assistant("one"), user("next"));
  req.tools = [{ ...other, inputSchema: { properties: { b: {}, a: {} }, type: "object" } }, read];
  assert.equal(text(await stream(model, req)), "two");
  assert.equal(events().filter((e) => e === "init").length, 1);
  for (const change of [
    () => { req.tools[0] = other; },
    () => { req.tools[0] = { ...other, description: "Different instructions" }; },
    () => { req.tools.pop(); },
    () => { req.prompt[0].content += " updated"; },
    () => { req.headers["X-Agy-Effort"] = "high"; },
  ]) {
    const before = events().filter((e) => e === "init").length;
    change();
    req.prompt.push(assistant("two"), user("next"));
    const answer = text(await stream(model, req));
    assert.equal(events().filter((e) => e === "init").length, before + 1);
    req.prompt.push(assistant(answer), user("next"));
    assert.equal(text(await stream(model, req)), "two");
    assert.equal(events().filter((e) => e === "init").length, before + 1);
  }
});

test("native tool calls resume the original ACP prompt with text and media", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("TOOL_TEST")]), tools: [read] };
  const first = await stream(model, req);
  const call = first.find((p) => p.type === "tool-call");
  assert.equal(call.toolName, "read");
  assert.deepEqual(JSON.parse(call.input), { path: "sample.txt" });
  assert.equal(first.at(-1).finishReason.unified, "tool-calls");
  const result = { type: "tool-result", toolCallId: call.toolCallId, toolName: call.toolName,
    output: { type: "text", value: "SYNTHETIC_OK" } };
  req.prompt.push({ role: "assistant", content: [{ ...call, input: JSON.parse(call.input) }] },
    { role: "tool", content: [result] }, { role: "user", content: [
      { type: "text", text: "Attached media from tool result:" }, { type: "file", mediaType: "image/png", data: "AQ==" },
    ] });
  assert.equal(text(await stream(model, req)), "ok");
  assert.equal(events().filter((e) => e === "prompt").length, 1);
  assert.ok(events().includes("tool-image"));
  assert.ok(!events().includes("unsafe"));
  await assert.rejects(stream(model, req), /409/);
  assert.equal(events().filter((e) => e === "prompt").length, 1);
});

test("a late tool result continues once after the MCP deadline without resending the task", async (t) => {
  const { model, events } = await fixture(t, {}, { toolHoldMs: 30 });
  const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  for (let i = 0; i < 100 && !events().includes("cancel"); i++) await delay(10);
  assert.ok(events().includes("cancel"));
  const result = { type: "tool-result", toolCallId: "other", toolName: "read",
    output: { type: "text", value: "SYNTHETIC_LATE_RESULT" } };
  req.prompt.push({ role: "assistant", content: [call] }, { role: "tool", content: [result] });
  await assert.rejects(stream(model, req), /409/);
  result.toolCallId = call.toolCallId;
  assert.equal(text(await stream(model, req)), "continued");
  await assert.rejects(stream(model, req), /409/);
  assert.equal(events().filter((e) => e === "init").length, 1);
  assert.equal(events().filter((e) => e === "prompt").length, 2);
  assert.equal(events().filter((e) => e === "late-result").length, 1);
});

test("an interruption invalidates a late tool result without cancelling twice", async (t) => {
  const { model, events, sdk } = await fixture(t, { HOLD_CANCEL: "1" }, { toolHoldMs: 30 });
  const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  for (let i = 0; i < 100 && !events().includes("cancel"); i++) await delay(10);
  assert.ok(events().includes("cancel"));
  sdk.interrupt("session-1", Date.now());
  req.prompt.push({ role: "assistant", content: [call] }, { role: "tool", content: [{
    type: "tool-result", toolCallId: call.toolCallId, toolName: call.toolName,
    output: { type: "text", value: "SYNTHETIC_LATE_RESULT" },
  }] });
  await assert.rejects(stream(model, req), /409/);
  await sdk.close();
  assert.equal(events().filter((v) => v === "cancel").length, 1);
  assert.ok(!events().includes("late-result"));
});

test("output while parked precedes the next parallel call exactly once", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("PARALLEL INTERLEAVE VISIBLE_WARNING")]), tools: [read] };
  const first = (await stream(model, req)).find((p) => p.type === "tool-call");
  await waitEvent(events, "queued");
  appendResult(req, first, "ok");
  const next = await stream(model, req);
  assert.deepEqual(next.filter((p) => p.delta).map((p) => [p.type, p.delta]),
    [["text-delta", "⚠ careful"], ["reasoning-delta", "middle"], ["text-delta", "after"]]);
  assert.equal(next.at(-2).type, "tool-call");
  appendResult(req, next.at(-2), "ok");
  assert.equal(text(await stream(model, req)), "done");
});

test("terminal errors while parked reach only the matching continuation", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("PARALLEL PARKED_ERROR")]), tools: [read] };
  const first = (await stream(model, req)).find((p) => p.type === "tool-call");
  await waitEvent(events, "cancel");
  const wrong = { ...req, prompt: req.prompt.slice() };
  appendResult(wrong, { ...first, toolCallId: "other" }, "ok");
  await assert.rejects(stream(model, wrong), /409/);
  appendResult(req, first, "ok");
  await assert.rejects(stream(model, req), /AGY_BRIDGE: 400/);
  await assert.rejects(stream(model, req), /409/);
  assert.equal(events().filter((e) => e === "prompt").length, 1);
});

for (const revoke of [false, true]) {
  test(`deferred parallel tools preserve order and check availability (revoke=${revoke})`, async (t) => {
    const { model, events } = await fixture(t, {}, { toolHoldMs: 5000 });
    const schedule = globalThis.setTimeout;
    let expire;
    t.mock.method(globalThis, "setTimeout", (fn, ms, ...args) => {
      if (ms > 4000 && ms <= 5000) expire = fn;
      return schedule(fn, ms, ...args);
    });
    const req = { ...request([user("PARALLEL SLOW_TOOL_TEST INTERLEAVE VISIBLE_WARNING")]), tools: [read] };
    const first = (await stream(model, req)).find((p) => p.type === "tool-call");
    assert.equal(JSON.parse(first.input).path, "first.txt");
    await waitEvent(events, "queued");
    expire();
    await waitEvent(events, "cancel");
    appendResult(req, first, "SYNTHETIC_LATE_RESULT");
    if (revoke) req.tools = [];
    let parts = await stream(model, req);
    if (revoke) assert.equal(text(parts), "⚠ carefulcontinued");
    if (!revoke) {
      const second = parts.find((p) => p.type === "tool-call");
      assert.ok(second, "second call lost after deferral");
      assert.equal(JSON.parse(second.input).path, "second.txt");
      assert.notEqual(second.toolCallId, first.toolCallId);
      assert.equal(events().filter((e) => e === "prompt").length, 1);
      await assert.rejects(stream(model, req), /409/);
      appendResult(req, second, "SECOND_RESULT");
      parts = await stream(model, req);
    }
    if (!revoke) assert.equal(text(parts), "continued");
    assert.equal(events().includes("both-results"), !revoke);
    assert.equal(events().filter((e) => e === "prompt").length, 2);
    assert.equal(events().filter((e) => e === "cancel").length, 1);
  });
}

for (const revoke of [false, true]) {
  test(`parallel tools agy had not sent before deferral still run (revoke=${revoke})`, { timeout: 6000 }, async (t) => {
    const { model, events } = await fixture(t, {}, { toolHoldMs: 30 });
    const req = { ...request([user("SERIAL SLOW_TOOL_TEST")]), tools: [read] };
    const first = (await stream(model, req)).find((p) => p.type === "tool-call");
    await waitEvent(events, "cancel");
    appendResult(req, first, "SYNTHETIC_LATE_RESULT");
    if (revoke) req.tools = [];
    let parts = await stream(model, req);
    if (!revoke) {
      const second = parts.find((p) => p.type === "tool-call");
      assert.ok(second, "unsent call lost after deferral");
      assert.equal(second.toolName, "read");
      assert.deepEqual(JSON.parse(second.input), { path: "second.txt" });
      appendResult(req, second, "SECOND_RESULT");
      parts = await stream(model, req);
    }
    assert.equal(text(parts), "continued");
    assert.equal(events().includes("both-results"), !revoke);
    assert.equal(events().filter((e) => e === "prompt").length, 2);
  });
}

async function twoReads(model, prompt) {
  const req = { ...request(prompt), tools: [read] };
  const usages = [];
  for (let i = 0; i < 3; i++) {
    const parts = await stream(model, req);
    usages.push(parts.at(-1).usage);
    if (i === 2) {
      assert.equal(text(parts), "ok");
      break;
    }
    const call = parts.find((p) => p.type === "tool-call");
    req.prompt.push({ role: "assistant", content: [call] }, { role: "tool", content: [{
      type: "tool-result", toolCallId: call.toolCallId, toolName: call.toolName,
      output: { type: "text", value: "SYNTHETIC_OK" },
    }] });
  }
  return usages;
}

test("each tool step reports its own context occupancy, not cumulative ACP consumption", async (t) => {
  const { model } = await fixture(t);
  const steps = await twoReads(model, [user("METER_TOOL_TEST")]);
  assert.deepEqual(steps.map(({ inputTokens: input, outputTokens: output }) =>
    input.noCache + input.cacheRead + output.total), [12156, 12260, 12318]);
  for (const { inputTokens: input, outputTokens: output } of steps) {
    assert.equal(input.total, input.noCache + input.cacheRead);
    assert.ok(input.noCache >= 0 && input.cacheRead >= 0 && output.total >= 0);
  }
  assert.equal(steps.at(-1).raw.totalTokens, 36734);
  assert.equal(steps.at(-1).raw.cachedReadTokens, 20091);
  assert.equal(steps.at(-1).raw.thoughtTokens, 134);
});

test("partial ACP counters cannot corrupt occupancy or invent an unmeasured prompt", async (t) => {
  const { model } = await fixture(t);
  const { usage } = await model.doGenerate(request([user("PARTIAL_USAGE")], "generate"));
  assert.equal(usage.inputTokens.cacheRead, 0);
  assert.equal(usage.inputTokens.noCache + usage.outputTokens.total, 121);
  const missing = await model.doGenerate(request([user("PARTIAL_USAGE MISSING_USAGE")], "generate"));
  assert.equal(missing.usage.inputTokens.total, undefined);
  assert.equal(missing.usage.inputTokens.noCache, undefined);
});

test("without an occupancy update only a single-step turn can use final usage directly", async (t) => {
  const { model, events } = await fixture(t);
  const first = user("FIRST_TEST");
  await stream(model, { ...request([first]), tools: [read] });
  const steps = await twoReads(model, [first, assistant("one"), user("MISSING_USAGE METER_TOOL_TEST")]);
  assert.equal(events().filter((e) => e === "init").length, 1);
  assert.deepEqual(steps.map((u) => u.inputTokens.total), [undefined, undefined, undefined]);
  assert.equal(steps.at(-1).raw.totalTokens, 36734);
  const single = await model.doGenerate(request([user("MISSING_USAGE")], "generate"));
  assert.equal(single.usage.inputTokens.total, 120);
  assert.equal(single.usage.outputTokens.total, 1);
});

test("compaction cannot take over a pending tool; unknown tool results cannot satisfy it", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  await stream(model, { ...request([user("summary")], "compaction"), tools: [read] });
  assert.equal(events().filter((e) => e === "read").length, 1);
  assert.ok(!events().includes("cancel"));
  const result = { type: "tool-result", toolCallId: "other", toolName: "read", output: { type: "text", value: "SYNTHETIC_OK" } };
  req.prompt.push({ role: "assistant", content: [call] }, { role: "tool", content: [result] });
  await assert.rejects(stream(model, req), /AGY_BRIDGE/);
  assert.ok(!events().includes("tool-result"));
  result.toolCallId = call.toolCallId;
  req.prompt[1] = user("another branch");
  await assert.rejects(stream(model, req), /409/);
  req.prompt[1] = user("TOOL_TEST");
  req.prompt[2].content[0] = { ...call, input: { path: "different" } };
  await assert.rejects(stream(model, req), /409/);
  req.prompt[2].content[0] = call;
  assert.equal(text(await stream(model, req)), "ok");
});

test("a matching result survives per-step reminders and tool metadata changes without replay", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  req.prompt.push({ role: "assistant", content: [call] }, { role: "tool", content: [{
    type: "tool-result", toolCallId: call.toolCallId, toolName: call.toolName,
    output: { type: "text", value: "SYNTHETIC_OK" },
  }] });
  req.prompt[0].content += "\nPer-step reminder";
  req.tools = [{ ...read, description: "Updated description" }];
  req.headers["X-Agy-Effort"] = "high";
  await assert.rejects(stream(model, req), /409/);
  req.headers["X-Agy-Effort"] = "low";
  assert.equal(text(await stream(model, req)), "ok");
  assert.equal(events().filter((e) => e === "prompt").length, 1);
  assert.equal(events().filter((e) => e === "tool-result").length, 1);
  req.prompt.push(assistant("ok"), user("next"));
  await stream(model, req);
  assert.equal(events().filter((e) => e === "system").length, 2);
});

test("a tool removed after execution cannot be called again on the same ACP prompt", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("REVOKE_TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  req.prompt.push({ role: "assistant", content: [call] }, { role: "tool", content: [{
    type: "tool-result", toolCallId: call.toolCallId, toolName: call.toolName,
    output: { type: "text", value: "SYNTHETIC_OK" },
  }] });
  req.toolChoice = { type: "none" };
  const parts = await stream(model, req);
  assert.equal(text(parts), "ok");
  assert.ok(!parts.some((p) => p.type === "tool-call"));
  assert.ok(!events().includes("unsafe"));
});

for (const [mode, code] of [["DENY", 403], ["LATE", 401], ["MULTILINE", 400], ["RATE", 429], ["FAIL", 502]]) {
  test(`native ${mode}: one sanitized error, no replay`, { timeout: 6000 }, async (t) => {
    const { model, events } = await fixture(t);
    await assert.rejects(stream(model, request([user(mode + "_TEST")])), (err) =>
      err.message.startsWith("AGY_BRIDGE: ") && err.message.includes(String(code)) && !err.message.includes("PRIVATE_DETAIL"));
    assert.equal(events().filter((e) => e === "prompt").length, 1);
  });
}
test("an exhausted quota fails the turn and reports when it resets", { timeout: 6000 }, async (t) => {
  const { model, events } = await fixture(t);
  await assert.rejects(stream(model, request([user("QUOTA_TEST")])),
    { message: "AGY_BRIDGE: 429 Individual quota reached. Resets in 3h42m48s." });
  assert.equal(events().filter((e) => e === "prompt").length, 1);
});

test("native recovery hides intermediate warnings and preserves images", async (t) => {
  const { model, events } = await fixture(t);
  const msg = user("RECOVER_TEST");
  msg.content.push({ type: "file", mediaType: "image/png", data: new Uint8Array([1]) });
  assert.equal(text(await stream(model, request([msg]))), "two");
  assert.ok(events().includes("image"));
});

test("split terminal diagnostics never become an answer", async (t) => {
  const { model } = await fixture(t);
  const { stream } = await model.doStream(request([user("SPLIT MULTILINE_TEST")]));
  const deltas = [];
  await assert.rejects(async () => {
    for await (const part of stream) if (part.delta) deltas.push(part.delta);
  }, /AGY_BRIDGE: 400/);
  assert.deepEqual(deltas, []);
});

test("a retry can recover with text in the same chunk", async (t) => {
  const { model } = await fixture(t);
  assert.equal(text(await stream(model, request([user("MERGED_RETRY")]))), "recovered");
});

test("a retry can recover directly into a tool call", { timeout: 6000 }, async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("RECOVER_TEST TOOL_TEST")]), tools: [read] };
  const parts = await stream(model, req);
  assert.equal(text(parts).trim(), "");
  assert.equal(parts.at(-1).finishReason.unified, "tool-calls");
  appendResult(req, parts.find((p) => p.type === "tool-call"), "SYNTHETIC_OK");
  assert.equal(text(await stream(model, req)), "ok");
  assert.equal(events().filter((e) => e === "prompt").length, 1);
});

test("a successful tool call resets the retry budget", async (t) => {
  const { model } = await fixture(t);
  const req = { ...request([user("RECOVER_TEST RETRY_AGAIN TOOL_TEST")]), tools: [read] };
  const first = (await stream(model, req)).find((p) => p.type === "tool-call");
  appendResult(req, first, "SYNTHETIC_OK");
  assert.equal(text(await stream(model, req)), "ok");
});
test("native context priming preserves UTF-8, drops intermediate output and sends the tail", async (t) => {
  const { model, events } = await fixture(t);
  const parts = await stream(model, request([user("a" + "🚲".repeat(50000) + " FIRST_TEST")]));
  assert.equal(text(parts), "one");
  assert.equal(events().filter((e) => e === "prompt").length, 2);
  assert.ok(!events().includes("truncated"));
});

test("a tool boundary flushes user-visible warnings, and abort while parked cancels once", async (t) => {
  const { model, events, sdk } = await fixture(t);
  const ctl = new AbortController();
  const parts = await stream(model, { ...request([user("WARN_TOOL_TEST")]), tools: [read], abortSignal: ctl.signal });
  assert.equal(text(parts), "⚠ careful");
  ctl.abort();
  await waitEvent(events, "cancel");
  await sdk.close();
  assert.equal(events().filter((e) => e === "cancel").length, 1);
  assert.ok(!events().includes("tool-result"));
});

test("OpenCode interruption cancels only the matching parked step without an abort signal", async (t) => {
  const { model, events, sdk } = await fixture(t);
  const shell = { ...read, name: "shell" };
  const req = { ...request([user("PARK_TEST")]), tools: [shell] };
  req.headers["X-Agy-Session-ID"] = "selected";
  const parts = await stream(model, req);
  assert.equal(parts.at(-1).finishReason.unified, "tool-calls");
  sdk.interrupt("selected", 1);
  sdk.interrupt("other", Date.now());
  await delay(30);
  assert.ok(!events().includes("cancel"));
  sdk.interrupt("selected", Date.now());
  await waitEvent(events, "cancel");
  await sdk.close();
  assert.equal(events().filter((e) => e === "cancel").length, 1);
  assert.ok(!events().includes("unexpected-resume"));
});

test("aborting initialization tears down the child before session/new", { timeout: 4000 }, async (t) => {
  const { model, events, sdk } = await fixture(t, { HANG_INIT: "1" });
  const ctl = new AbortController();
  const pending = stream(model, { ...request([user("next")]), abortSignal: ctl.signal });
  while (!events().includes("init")) await delay(10);
  ctl.abort();
  await assert.rejects(pending, { name: "AbortError" });
  await sdk.close();
  assert.deepEqual(events(), ["init"]);
});
test("native abort before opening and midstream reader cancellation without AbortSignal", async (t) => {
  const { model, events, sdk } = await fixture(t);
  const req = request([user("HANG_TEST")]);
  await assert.rejects(stream(model, { ...req, abortSignal: AbortSignal.abort() }), { name: "AbortError" });
  assert.ok(!events().includes("init"));
  const reader = (await model.doStream(req)).stream.getReader();
  while ((await reader.read()).value.type !== "text-delta") {}
  await reader.cancel();
  await sdk.close();
  assert.equal(events().filter((e) => e === "cancel").length, 1);
});
test("aborting an active stream does not cancel the following turn", async (t) => {
  const { model, events, sdk } = await fixture(t);
  const ctl = new AbortController();
  const req = { ...request([user("HANG_TEST")]), abortSignal: ctl.signal };
  const reader = (await model.doStream(req)).stream.getReader();
  while ((await reader.read()).value.type !== "text-delta") {}
  ctl.abort();
  await assert.rejects(reader.read(), { name: "AbortError" });
  assert.equal(text(await stream(model, request([user("next")]))), "two");
  await sdk.close();
  assert.equal(events().filter((e) => e === "cancel").length, 1);
});

const line = (n, variant = 0) =>
  `${n}: ${crypto.createHash("sha256").update(`${n}:${variant}`).digest("hex").repeat(2).slice(0, 116)}`;
// 1000 unique lines are ~125 KB; these overlapping ranges add ~90 KB of repeats.
const overlaps = [[1, 600], [250, 750], [400, 1000]];
function readHistory(ranges, { path: file = () => "src/big.txt", variant = () => 0 } = {}) {
  const prompt = [user("COMPACT_READS")];
  ranges.forEach(([from, to], i) => {
    const input = { path: file(i), offset: from, limit: to - from + 1 };
    const value = Array.from({ length: input.limit }, (_, k) => line(from + k, variant(i))).join("\n");
    prompt.push({ role: "assistant", content: [{ type: "tool-call", toolCallId: `r${i}`, toolName: "read", input }] },
      { role: "tool", content: [{ type: "tool-result", toolCallId: `r${i}`, toolName: "read", output: { type: "text", value } }] });
  });
  return prompt;
}
const prompts = (events) => events().filter((e) => e === "prompt").length;

test("nativeCompactReads sends overlapping read results once for compaction and leaves messages untouched", async (t) => {
  const prompt = readHistory(overlaps);
  const values = prompt.flatMap((m) => m.content).map((p) => p.output?.value ?? "");
  const total = values.reduce((n, v) => n + Buffer.byteLength(v), 0);
  assert.ok(total > 205000 && total < 225000);
  assert.ok(values.flatMap((v) => v.split("\n")).every((l) => Buffer.byteLength(l) < 1000));
  const before = structuredClone(prompt);
  const { model, events } = await fixture(t, {}, { nativeCompactReads: true });
  await stream(model, request(prompt, "compaction"));
  assert.equal(prompts(events), 1);
  assert.deepEqual(prompt, before);
});

test("read results are not deduplicated without the option or for other request kinds", async (t) => {
  const off = await fixture(t);
  await stream(off.model, request(readHistory(overlaps), "compaction"));
  assert.equal(prompts(off.events), 2);
  const on = await fixture(t, {}, { nativeCompactReads: true });
  await stream(on.model, request(readHistory(overlaps), "generate"));
  assert.equal(prompts(on.events), 2);
});

test("nativeCompactReads keeps lines whose content or path differs", async (t) => {
  const cases = {
    "changed content": readHistory(overlaps, { variant: (i) => i }),
    "different files": readHistory(overlaps, { path: (i) => `src/file-${i}.txt` }),
  };
  for (const [name, prompt] of Object.entries(cases)) {
    const { model, events } = await fixture(t, {}, { nativeCompactReads: true });
    await stream(model, request(prompt, "compaction"));
    assert.equal(prompts(events), 2, name);
  }
});

test("nativeMetrics reports only aggregate turn and compaction counters", async (t) => {
  const lines = [];
  t.mock.method(console, "error", (line) => lines.push(line));
  const off = await fixture(t);
  await stream(off.model, request([user("FIRST_TEST")]));
  assert.deepEqual(lines, []);
  const { model } = await fixture(t, {}, { nativeMetrics: true, nativeCompactReads: true });
  await stream(model, { ...request([user("FIRST_TEST")]), tools: [read] });
  await twoReads(model, [user("FIRST_TEST"), assistant("one"), user("METER_TOOL_TEST")]);
  await stream(model, { ...request(readHistory(overlaps), "compaction"), tools: [read] });
  assert.equal(lines.length, 3);
  for (const line of lines) {
    assert.match(line, /^agy-acp-bridge: native kind=(primary|compaction) reused=(true|false) tools=\d+ prompts=\d+ repeatedLines=\d+ savedBytes=\d+ ms=\d+$/);
  }
  assert.match(lines[1], /reused=true tools=2 prompts=1/);
  assert.match(lines[2], /kind=compaction reused=false tools=0 prompts=1 repeatedLines=702 savedBytes=[1-9]\d+/);
});

for (const [mode, drop] of [[undefined], ["off"], ["observe"], ["adaptive"], ["adaptive", 500], ["adaptive", 0]]) {
  const scenario = drop === undefined ? "and rereads" : `after a context drop to ${drop}`;
  test(`live read results: ${mode ?? "default"} preserves history ${scenario}`, async (t) => {
    const logs = [];
    t.mock.method(console, "error", (line) => logs.push(line));
    const { model, events, dir } = await fixture(t, {}, { nativeReadDedup: mode, nativeMetrics: true });
    const task = drop === undefined ? "LIVE_READS" : `LIVE_READS DROP_OCCUPANCY${drop === 0 ? "_ZERO" : ""}`;
    const req = { ...request([user(task)]), tools: [read] };
    const base = `1: ${"private".repeat(24)}\n2: ${"α".repeat(100)}`;
    for (let turn = 0; turn < 2; turn++) {
      if (turn) req.prompt.push(assistant("done"), user(task));
      for (let i = 0; i < 3; i++) {
        const call = (await stream(model, req)).find((p) => p.type === "tool-call");
        assert.equal(call.toolName, "read");
        const value = i ? `${base}\n3: NEW_LINE` : base;
        const output = Object.freeze({ type: "text", value });
        req.prompt.push({ role: "assistant", content: [call] }, { role: "tool", content: [{
          type: "tool-result", toolCallId: call.toolCallId, toolName: "read", output,
        }] });
      }
      assert.equal(text(await stream(model, req)), "done");
      assert.equal(req.prompt.at(-1).content[0].output.value, `${base}\n3: NEW_LINE`);
    }
    const pattern = drop !== undefined ? ["full", "full", "reference"] : ["full", mode === "adaptive" ? "reference" : "full", "full"];
    assert.deepEqual(events().filter((v) => ["full", "reference", "missing-tail"].includes(v)), [...pattern, ...pattern]);
    assert.equal(events().filter((v) => v === "init").length, 1);
    assert.equal(logs.length, 2);
    const file = path.join(dir, "agy-acp-bridge", "native", "read-metrics.log");
    if (!mode || mode === "off") assert.equal(fs.existsSync(file), false);
    else assert.deepEqual(fs.readFileSync(file, "utf8").trim().split("\n"), logs);
    for (const line of logs) {
      assert.doesNotMatch(line, /private|sample\.txt|session-1|NEW_LINE/);
      if (!mode || mode === "off") assert.doesNotMatch(line, /dedup=/);
      else {
        assert.match(line, new RegExp(`dedup=${mode} liveReads=3 liveBytes=\\d+ wouldSaveBytes=[1-9]\\d+`));
        assert.match(line, mode === "adaptive" ? /liveSavedBytes=[1-9]\d+/ : /liveSavedBytes=0/);
      }
    }
});
}

async function pendingReads(model) {
  const req = { ...request([user("LIVE_READS")]), tools: [read] };
  const value = `1: ${"a".repeat(100)}\n2: ${"b".repeat(100)}`;
  for (let i = 0; i < 3; i++) {
    const call = (await stream(model, req)).find((p) => p.type === "tool-call");
    const output = { type: "text", value: i ? `${value}\n3: NEW_LINE` : value };
    req.prompt.push({ role: "assistant", content: [call] }, { role: "tool", content: [{
      type: "tool-result", toolCallId: call.toolCallId, toolName: "read", output,
    }] });
  }
  return req;
}

for (const mode of ["observe", "adaptive"]) {
  test(`live read metrics survive ${mode} compaction and count each result once`, async (t) => {
    const { model, events, dir, sdk } = await fixture(t, {}, { nativeReadDedup: mode, nativeMetrics: true });
    t.mock.method(console, "error", () => {});
    const file = path.join(dir, "agy-acp-bridge", "native", "read-metrics.log");
    const req = await pendingReads(model);
    const summary = request([user("summary")], "compaction");
    await stream(model, { ...summary, headers: { ...summary.headers, "x-agy-session-id": "another" } });
    assert.equal(fs.existsSync(file), false);
    await stream(model, summary);
    const first = fs.readFileSync(file, "utf8");
    assert.match(first, /kind=primary .*tools=3 prompts=1 .*liveReads=2 .*wouldSaveBytes=[1-9]\d+ .*segment=compaction/);
    assert.match(first, mode === "adaptive" ? /liveSavedBytes=[1-9]\d+/ : /liveSavedBytes=0/);
    await stream(model, summary);
    assert.equal(fs.readFileSync(file, "utf8"), first);
    assert.equal(text(await stream(model, req)), "done");
    assert.equal(events().filter((s) => s === "reference").length, mode === "adaptive" ? 1 : 0);
    await sdk.close();
    const lines = fs.readFileSync(file, "utf8").trim().split("\n");
    assert.equal(lines.length, 2);
    assert.match(lines[1], /tools=0 prompts=0 .*liveReads=1 .*wouldSaveBytes=0 liveSavedBytes=0/);
  });
}

test("live read metrics survive replacement without a native summary request", async (t) => {
  const { model, dir, sdk } = await fixture(t, {}, { nativeReadDedup: "observe", nativeMetrics: true });
  t.mock.method(console, "error", () => {});
  await pendingReads(model);
  await stream(model, request([user("replacement")]));
  await sdk.close();
  const file = path.join(dir, "agy-acp-bridge", "native", "read-metrics.log");
  const lines = fs.readFileSync(file, "utf8").trim().split("\n");
  assert.equal(lines.length, 2);
  assert.match(lines[0], /liveReads=2 .*segment=closed/);
  assert.match(lines[1], /liveReads=0 /);
});

test("live read metrics survive deferral and are not counted again on close", async (t) => {
  const { model, dir, sdk, events } = await fixture(t, {}, {
    nativeReadDedup: "adaptive", nativeMetrics: true, toolHoldMs: 5000,
  });
  t.mock.method(console, "error", () => {});
  const schedule = globalThis.setTimeout;
  let defer;
  t.mock.method(globalThis, "setTimeout", (fn, ms, ...args) => {
    if (ms > 4000 && ms <= 5000) defer = fn;
    return schedule(fn, ms, ...args);
  });
  await pendingReads(model);
  defer();
  const file = path.join(dir, "agy-acp-bridge", "native", "read-metrics.log");
  const line = fs.readFileSync(file, "utf8");
  assert.match(line, /liveReads=2 .*liveSavedBytes=[1-9]\d+ segment=deferred/);
  await sdk.close();
  assert.equal(fs.readFileSync(file, "utf8"), line);
  assert.equal(events().filter((v) => v === "prompt").length, 1);
});

test("live read metrics are bounded and a cache failure leaves the turn successful", async (t) => {
  const { model, dir } = await fixture(t, {}, { nativeReadDedup: "observe", nativeMetrics: true });
  const logs = [];
  t.mock.method(console, "error", (line) => logs.push(line));
  const root = path.join(dir, "agy-acp-bridge", "native");
  fs.mkdirSync(root, { recursive: true });
  const file = path.join(root, "read-metrics.log");
  fs.writeFileSync(file, "x".repeat(65535));
  assert.equal(text(await stream(model, request([user("FIRST_TEST")]))), "one");
  assert.equal(fs.readFileSync(file, "utf8"), logs[0] + "\n");
  fs.unlinkSync(file);
  fs.mkdirSync(file);
  assert.equal(text(await stream(model, request([user("another")]))), "two");
});

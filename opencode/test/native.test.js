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
  assert.ok(!events().includes("agy-prompt"), "agy must not add its own instructions or the user's skills");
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

const rules = `SYSTEM_MARK\n${"Rule\n".repeat(60)}`;
const updates = (events) => events().filter((e) => /^(bad-)?update/.test(e));
const added = (line) => `These lines are new. Follow them from now on: ${line}`;
const removed = (line) => `These lines no longer apply: ${line}`;

test("a small change in the system prompt reaches the open session", async (t) => {
  const { model, events } = await fixture(t);
  const req = request([user("FIRST_TEST")]);
  for (const line of ["", "REMINDER\n", "REMINDER\n", "OTHER\n", "", "\n"]) {
    req.prompt[0].content = `${rules}${line}Last line`;
    req.prompt.push(assistant(text(await stream(model, req))), user("next"));
  }
  assert.deepEqual(updates(events), [`update: ${added("REMINDER")}`,
    `update: ${removed("REMINDER")} ${added("OTHER")}`, `update: ${removed("OTHER")}`]);
  assert.equal(inits(events), 1);
  assert.ok(!events().includes("duplicated-system"));
});

// Next to a tool result, models ignore the change or take it for part of that result.
test("a system prompt change during a turn waits for the next message", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("TOOL_TEST")]), tools: [read] };
  req.prompt[0].content = rules;
  appendResult(req, (await stream(model, req)).find((p) => p.type === "tool-call"), "SYNTHETIC_OK");
  req.prompt[0].content = `${rules}REMINDER`;
  assert.equal(text(await stream(model, req)), "ok");
  assert.deepEqual(updates(events), []);
  req.prompt.push(assistant("ok"), user("next"));
  assert.equal(text(await stream(model, req)), "two");
  assert.deepEqual(updates(events), [`update: ${added("REMINDER")}`]);
  assert.equal(inits(events), 1);
});

test("a system prompt change opens another session when agy does not run hooks", async (t) => {
  const { model, events } = await fixture(t, { NO_HOOKS: "1" });
  const req = request([user("FIRST_TEST")]);
  for (const [line, sessions] of [["", 1], ["", 1], ["REMINDER", 2], ["REMINDER", 2]]) {
    req.prompt[0].content = rules + line;
    req.prompt.push(assistant(text(await stream(model, req))), user("next"));
    assert.equal(inits(events), sessions);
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

// agy 1.6.3 hides tool output over 10,240 bytes behind a file path that the native agent cannot open.
test("a result agy would hide reaches the model in a new prompt of the same session", { timeout: 6000 }, async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  // 3,400 characters, 10,200 bytes.
  appendResult(req, call, "€".repeat(3400) + "SYNTHETIC_LATE_RESULT");
  assert.equal(text(await stream(model, req)), "continued");
  assert.equal(events().filter((e) => e === "init").length, 1);
  assert.equal(events().filter((e) => e === "prompt").length, 2);
  assert.equal(events().filter((e) => e === "cancel").length, 1);
  assert.ok(!events().includes("rebuilt"));
  await assert.rejects(stream(model, req), /409/);
  req.prompt.push(assistant("continued"), user("next"));
  assert.equal(text(await stream(model, req)), "two");
  assert.equal(events().filter((e) => e === "init").length, 1);
});

test("a large image from a tool reaches the model too", { timeout: 6000 }, async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  appendResult(req, call, "SYNTHETIC_LATE_RESULT");
  req.prompt.push({ role: "user", content: [{ type: "text", text: "Attached media from tool result:" },
    { type: "file", mediaType: "image/png", data: "A".repeat(20000) }] });
  assert.equal(text(await stream(model, req)), "continued");
  assert.ok(events().includes("image"));
});

test("a result agy shows in full stays on the original prompt", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  appendResult(req, call, "SYNTHETIC_OK".padEnd(10000, "x"));
  assert.equal(text(await stream(model, req)), "ok");
  assert.equal(events().filter((e) => e === "prompt").length, 1);
  assert.ok(!events().includes("cancel"));
});

for (const calls of ["PARALLEL", "SERIAL"]) {
  test(`a large first result keeps the remaining parallel calls (${calls})`, { timeout: 6000 }, async (t) => {
    const { model, events } = await fixture(t);
    const req = { ...request([user(`${calls} SLOW_TOOL_TEST`)]), tools: [read] };
    const first = (await stream(model, req)).find((p) => p.type === "tool-call");
    appendResult(req, first, "x".repeat(12000) + "SYNTHETIC_LATE_RESULT");
    const second = (await stream(model, req)).find((p) => p.type === "tool-call");
    assert.deepEqual(JSON.parse(second.input), { path: "second.txt" });
    appendResult(req, second, "x".repeat(12000) + "SECOND_RESULT");
    assert.equal(text(await stream(model, req)), "continued");
    assert.ok(events().includes("both-results"));
    assert.equal(events().filter((e) => e === "prompt").length, 2);
    assert.equal(events().filter((e) => e === "cancel").length, 1);
  });
}

test("a pause also works when agy waits for its MCP call before confirming it", { timeout: 6000 }, async (t) => {
  const { model, events } = await fixture(t, { CANCEL_AFTER_ANSWER: "1" });
  const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  appendResult(req, call, "x".repeat(12000) + "SYNTHETIC_LATE_RESULT");
  assert.equal(text(await stream(model, req)), "continued");
  assert.equal(events().filter((e) => e === "cancel").length, 1);
});

test("a large result fails promptly when agy never confirms the pause", { timeout: 6000 }, async (t) => {
  const { model } = await fixture(t, { HOLD_CANCEL: "1" });
  const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  const schedule = globalThis.setTimeout;
  t.mock.method(globalThis, "setTimeout", (fn, ms, ...args) => schedule(fn, ms === 60000 ? 30 : ms, ...args));
  appendResult(req, call, "x".repeat(12000));
  await assert.rejects(stream(model, req), /AGY_BRIDGE: 504/);
});

for (const lost of ["plugin reload", "process expiry"]) {
  test(`a tool result continues from the history after a ${lost}`, { timeout: 6000 }, async (t) => {
    let { model, events, sdk } = await fixture(t, {}, { toolHoldMs: lost === "process expiry" ? 30 : undefined });
    let expire;
    const schedule = globalThis.setTimeout;
    t.mock.method(globalThis, "setTimeout", (fn, ms, ...args) => {
      if (ms === 1800000) expire = fn;
      return schedule(fn, ms, ...args);
    });
    const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
    const call = (await stream(model, req)).find((p) => p.type === "tool-call");
    if (lost === "plugin reload") {
      await sdk.close();
      ({ model, events, sdk } = await fixture(t));
    } else {
      await waitEvent(events, "cancel");
      expire();
    }
    const before = events().filter((e) => e === "prompt").length;
    appendResult(req, call, "SYNTHETIC_LATE_RESULT");
    assert.equal(text(await stream(model, req)), "continued");
    assert.ok(events().includes("rebuilt"));
    assert.equal(events().filter((e) => e === "prompt").length, before + 1);
    await assert.rejects(stream(model, req), /409/);
    req.prompt.push(assistant("continued"), user("next"));
    assert.equal(text(await stream(model, req)), "two");
    assert.equal(events().filter((e) => e === "rebuilt").length, 1);
  });
}

// OpenCode 2.6.7 appends this to the request, not to the history, when an agent reaches its `steps`.
const lastStep = (text = "This is your last step: tools won't run. Reply with what you did, what's left, and what to do next.") =>
  assistant(text);
const inits = (events) => events().filter((e) => e === "init").length;

for (const [size, value, prompts] of [["small", "SYNTHETIC_OK", 1], ["large", "x".repeat(12000) + "SYNTHETIC_LATE_RESULT", 2]]) {
  test(`the step limit keeps the session with a ${size} result, and the next message reuses it`, { timeout: 6000 }, async (t) => {
    const { model, events } = await fixture(t);
    const req = { ...request([user(prompts === 1 ? "TOOL_TEST" : "SLOW_TOOL_TEST")]), tools: [read] };
    const call = (await stream(model, req)).find((p) => p.type === "tool-call");
    appendResult(req, call, value);
    const answer = text(await stream(model, { ...req, prompt: [...req.prompt, lastStep()] }));
    assert.equal(answer, prompts === 1 ? "ok" : "continued");
    assert.ok(events().includes("last-step"));
    assert.equal(events().filter((e) => e === "prompt").length, prompts);
    req.prompt.push(assistant(answer), user("next"));
    assert.equal(text(await stream(model, req)), "two");
    assert.equal(inits(events), 1);
    assert.equal(events().filter((e) => e === "last-step").length, 1);
  });
}

for (const [version, note] of [["2.6", undefined], ["2.5", "CRITICAL - MAXIMUM STEPS REACHED\n\nThe maximum number of steps"]]) {
  test(`the step limit of OpenCode ${version} also applies right after a user message`, async (t) => {
    const { model, events } = await fixture(t);
    await stream(model, request([user("FIRST_TEST")]));
    const prompt = [user("FIRST_TEST"), assistant("one"), user("next")];
    assert.equal(text(await stream(model, request([...prompt, lastStep(note)]))), "two");
    assert.ok(events().includes("last-step"));
    assert.equal(text(await stream(model, request([...prompt, assistant("two"), user("again")]))), "two");
    assert.equal(inits(events), 1);
  });
}

// A restart can cut a reply, and OpenCode resumes from it.
test("a reply cut by a restart is not a step limit", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("TOOL_TEST"), assistant("Next, my last step")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  assert.ok(call, "tools must still run");
  appendResult(req, call, "SYNTHETIC_OK");
  assert.equal(text(await stream(model, req)), "ok");
  assert.equal(inits(events), 1);
});

test("parallel calls still queued at the step limit are refused, not offered", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("PARALLEL")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  appendResult(req, call, "ok");
  const parts = await stream(model, { ...req, prompt: [...req.prompt, lastStep()] });
  assert.ok(!parts.some((p) => p.type === "tool-call"));
  assert.equal(text(parts), "partial");
  assert.ok(events().includes("disabled"));
});

test("a paused prompt tells the model which parallel calls the step limit skipped", { timeout: 6000 }, async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("SERIAL SLOW_TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  appendResult(req, call, "x".repeat(12000) + "SYNTHETIC_LATE_RESULT");
  const parts = await stream(model, { ...req, prompt: [...req.prompt, lastStep()] });
  assert.ok(!parts.some((p) => p.type === "tool-call"));
  assert.equal(text(parts), "continued");
  assert.ok(events().includes("skipped") && events().includes("last-step"));
  assert.equal(inits(events), 1);
});

test("on the last step only a tool the note names can run", async (t) => {
  for (const [note, outcome] of [[undefined, "disabled"], ["This is your last step: only read will run. Call read now with your result.", "second-result"]]) {
    const { model, events, sdk } = await fixture(t);
    const req = { ...request([user("EAGER TOOL_TEST")]), tools: [read] };
    const call = (await stream(model, req)).find((p) => p.type === "tool-call");
    appendResult(req, call, "SYNTHETIC_OK");
    const parts = await stream(model, { ...req, prompt: [...req.prompt, lastStep(note)] });
    const again = parts.find((p) => p.type === "tool-call");
    assert.equal(Boolean(again), outcome === "second-result");
    if (again) {
      appendResult(req, again, "SYNTHETIC_OK");
      await stream(model, req);
    } else {
      // What follows a refused call comes from another model call, so it starts its own block.
      assert.deepEqual(parts.filter((p) => p.type === "text-delta").map((p) => [p.id, p.delta]), [["1", "checking"], ["2", "ok"]]);
    }
    assert.ok(events().includes(outcome));
    await sdk.close();
  }
});

test("a lost process also gets the step limit, and later messages reuse the new one", { timeout: 6000 }, async (t) => {
  const first = await fixture(t);
  const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  const call = (await stream(first.model, req)).find((p) => p.type === "tool-call");
  await first.sdk.close();
  const { model, events } = await fixture(t);
  appendResult(req, call, "SYNTHETIC_LATE_RESULT");
  assert.equal(text(await stream(model, { ...req, prompt: [...req.prompt, lastStep()] })), "continued");
  assert.ok(events().includes("rebuilt") && events().includes("last-step"));
  req.prompt.push(assistant("continued"), user("next"));
  assert.equal(text(await stream(model, req)), "two");
  assert.equal(inits(events), 1);
});

// During a turn OpenCode puts new messages, background results and system updates after the tool result, as user messages.
const arrived = user("MID_TURN_MESSAGE");
const arrivals = (events) => events().filter((e) => e.includes("MID_TURN"));

for (const [size, value] of [["small", "SYNTHETIC_LATE_RESULT"], ["large", "x".repeat(12000) + "SYNTHETIC_LATE_RESULT"]]) {
  test(`a message that arrives with a ${size} result keeps the session, and the next turn reuses it`, { timeout: 6000 }, async (t) => {
    const { model, events } = await fixture(t);
    const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
    const call = (await stream(model, req)).find((p) => p.type === "tool-call");
    appendResult(req, call, value);
    req.prompt.push(arrived);
    assert.equal(text(await stream(model, req)), "continued");
    assert.deepEqual(arrivals(events), ["LATE_RESULT MID_TURN"]);
    req.prompt.push(assistant("continued"), user("next"));
    assert.equal(text(await stream(model, req)), "two");
    assert.equal(prompts(events), 3);
    assert.equal(inits(events), 1);
  });
}

for (const calls of ["PARALLEL", "SERIAL"]) {
  test(`a message that arrives between parallel calls follows all their results (${calls})`, { timeout: 6000 }, async (t) => {
    const { model, events } = await fixture(t);
    const req = { ...request([user(`${calls} SLOW_TOOL_TEST`)]), tools: [read] };
    const image = { type: "file", mediaType: "image/png", data: "AQ==" };
    const first = (await stream(model, req)).find((p) => p.type === "tool-call");
    appendResult(req, first, "SYNTHETIC_LATE_RESULT");
    req.prompt.push({ role: "user", content: [{ type: "text", text: "Attached media from tool result:" }, image] },
      { role: "user", content: [...arrived.content, image] });
    const second = (await stream(model, req)).find((p) => p.type === "tool-call");
    assert.deepEqual(JSON.parse(second.input), { path: "second.txt" });
    appendResult(req, second, "SECOND_RESULT");
    assert.equal(text(await stream(model, req)), "continued");
    assert.deepEqual(arrivals(events), ["LATE_RESULT IMAGE SECOND_RESULT MID_TURN IMAGE"]);
    assert.equal(prompts(events), 2);
    assert.equal(inits(events), 1);
  });
}

test("a message that arrives at the step limit reaches the same session with it", { timeout: 6000 }, async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  appendResult(req, call, "SYNTHETIC_LATE_RESULT");
  req.prompt.push(arrived);
  assert.equal(text(await stream(model, { ...req, prompt: [...req.prompt, lastStep()] })), "continued");
  assert.deepEqual(arrivals(events), ["LATE_RESULT MID_TURN"]);
  assert.ok(events().includes("last-step"));
  assert.equal(inits(events), 1);
});

// The history holds the result and the message, so the turn can go on without the open session.
for (const [reason, change] of Object.entries({
  "its process is gone": ({ sdk }) => sdk.forget("session-1"),
  "the user interrupted the tool": ({ sdk }) => sdk.interrupt("session-1", Date.now()),
  "the history changed": ({ req }) => { req.prompt[1] = user("TOOL_TEST edited"); },
  "the model changed": ({ req }) => { req.headers["X-Agy-Effort"] = "high"; },
})) {
  test(`a message continues from the history when ${reason}`, { timeout: 6000 }, async (t) => {
    const { model, events, sdk } = await fixture(t);
    const req = { ...request([user("TOOL_TEST")]), tools: [read] };
    const call = (await stream(model, req)).find((p) => p.type === "tool-call");
    change({ req, sdk });
    appendResult(req, call, "SYNTHETIC_LATE_RESULT");
    req.prompt.push(arrived);
    assert.equal(text(await stream(model, req)), "continued");
    assert.deepEqual(arrivals(events), ["LATE_RESULT MID_TURN"]);
    assert.equal(inits(events), 2);
  });
}

test("a message continues from the history when agy failed while the tool ran", { timeout: 6000 }, async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("PARALLEL PARKED_ERROR")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  await waitEvent(events, "cancel");
  appendResult(req, call, "SYNTHETIC_LATE_RESULT");
  req.prompt.push(arrived);
  assert.equal(text(await stream(model, req)), "continued");
  assert.equal(inits(events), 2);
});

test("a step that fails while taking a message can be retried", { timeout: 6000 }, async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...request([user("TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  appendResult(req, call, "SYNTHETIC_LATE_RESULT");
  req.prompt.push(arrived);
  // Here the simulated agy never confirms the pause.
  const schedule = globalThis.setTimeout;
  const { mock } = t.mock.method(globalThis, "setTimeout", (fn, ms, ...args) => schedule(fn, ms === 60000 ? 30 : ms, ...args));
  await assert.rejects(stream(model, req), /AGY_BRIDGE: 504/);
  mock.restore();
  assert.equal(text(await stream(model, req)), "continued");
  assert.equal(inits(events), 2);
});

// OpenCode asks for a summary with the conversation as it is, plus one more user message.
const summary = (req, message = "MID_TURN_SUMMARY") => ({ ...req,
  headers: { ...req.headers, "X-Agy-Request-Kind": "compaction" }, prompt: [...req.prompt, user(message)] });

for (const calls of ["", "PARALLEL INTERLEAVE", "SERIAL"]) {
  test(`the open session writes the summary during a turn (${calls || "one call"})`, { timeout: 6000 }, async (t) => {
    const { model, events } = await fixture(t);
    const req = { ...request([user(`${calls} SLOW_TOOL_TEST`)]), tools: [read] };
    req.prompt[0].content = rules;
    const call = (await stream(model, req)).find((p) => p.type === "tool-call");
    if (calls.includes("INTERLEAVE")) await waitEvent(events, "queued");
    appendResult(req, call, "SYNTHETIC_LATE_RESULT");
    req.prompt[0].content = `${rules}MID_TURN_RULE`;
    const parts = await stream(model, summary(req));
    assert.equal(text(parts), "continued", "only the summary");
    assert.ok(!parts.some((p) => p.type === "tool-call" || p.type === "reasoning-delta"));
    assert.deepEqual(arrivals(events), ["LATE_RESULT MID_TURN MID_TURN"], "what a plugin adds follows the request");
    assert.equal(events().includes("skipped"), calls !== "", "calls that never ran are named");
    assert.equal(inits(events), 1);
    // The summary replaces the history, so the conversation goes on in another session.
    assert.equal(text(await stream(model, { ...request([user("checkpoint")]), tools: [read] })), "two");
    assert.equal(inits(events), 2);
  });
}

test("the open session writes the summary between turns, and its retry", async (t) => {
  const { model, events } = await fixture(t, { NO_HOOKS: "1" });
  const req = { ...request([user("FIRST_TEST")]), tools: [read] };
  req.prompt[0].content = rules;
  req.prompt.push(assistant(text(await stream(model, req))));
  req.prompt[0].content = `${rules}MID_TURN_RULE`;
  const first = summary(req);
  assert.equal(text(await stream(model, first)), "two");
  // OpenCode asks again, without the first reply, when it did not follow the format.
  const retry = await stream(model, summary(first, "MID_TURN_RETRY TOOL_TEST"));
  assert.deepEqual(arrivals(events), ["MID_TURN MID_TURN", "MID_TURN MID_TURN"]);
  assert.equal(text(retry), "denied", "no tool runs during a summary");
  assert.ok(!retry.some((p) => p.type === "tool-call"));
  assert.equal(inits(events), 1);
  await stream(model, { ...request([user("checkpoint")]), tools: [read] });
  assert.equal(inits(events), 2);
});

test("a turn can go on after its summary is interrupted", { timeout: 6000 }, async (t) => {
  const { model, events } = await fixture(t, { HOLD_CANCEL: "1" });
  const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  appendResult(req, (await stream(model, req)).find((p) => p.type === "tool-call"), "SYNTHETIC_LATE_RESULT");
  const ctl = new AbortController();
  const pending = stream(model, { ...summary(req), abortSignal: ctl.signal });
  await waitEvent(events, "cancel");
  ctl.abort();
  await assert.rejects(pending, { name: "AbortError" });
  assert.equal(text(await stream(model, req)), "continued");
  assert.ok(events().includes("rebuilt"));
});

for (const [reason, options, cut] of [
  ["another model writes it", { nativeCompactionModel: "gemini-4-hydrogen-low" }],
  ["it leaves out the running step", {}, 2],
]) {
  test(`a summary does not touch the open session when ${reason}`, async (t) => {
    const { model, events } = await fixture(t, {}, options);
    const req = { ...request([user("TOOL_TEST")]), tools: [read] };
    const call = (await stream(model, req)).find((p) => p.type === "tool-call");
    appendResult(req, call, "SYNTHETIC_OK");
    await stream(model, summary({ ...req, prompt: req.prompt.slice(0, cut) }, "next"));
    assert.equal(inits(events), 2);
    assert.ok(!events().includes("cancel"));
    assert.equal(text(await stream(model, req)), "ok");
    assert.equal(inits(events), 2);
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

const split = ({ inputTokens: input, outputTokens: output }) =>
  [input.noCache, input.cacheRead, output.total, output.reasoning];

test("each step reports the output, reasoning and cache agy measured for its model calls", async (t) => {
  const { model } = await fixture(t);
  const req = { ...request([user("STEP_USAGE")]), tools: [read] };
  const parts = await stream(model, req);
  // Two model calls before the tool. The context is what the second one used: 9604 + 80.
  assert.deepEqual(split(parts.at(-1).usage), [8423, 0, 1261, 1200]);
  appendResult(req, parts.find((p) => p.type === "tool-call"), "SYNTHETIC_OK");
  assert.deepEqual(split((await stream(model, req)).at(-1).usage), [3561, 6149, 37, 34]);
});

test("context loaded in several prompts counts as new input, not as cached", async (t) => {
  const { model } = await fixture(t);
  const { usage } = await model.doGenerate(request([user(`CHUNK_USAGE ${"x".repeat(200000)} CHUNK_USAGE`)], "compaction"));
  assert.deepEqual(split(usage), [110000, 0, 11, 5]);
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
test("a signed-out agy asks the user to sign in", { timeout: 6000 }, async (t) => {
  const { model } = await fixture(t, { SIGNED_OUT: "1" });
  await assert.rejects(stream(model, request([user("FIRST_TEST")])),
    { message: "AGY_BRIDGE: 401 Sign in to Antigravity again: run agy in a terminal." });
});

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
  const req = { ...request([user("WARN_TOOL_TEST")]), tools: [read] };
  const parts = await stream(model, { ...req, abortSignal: ctl.signal });
  assert.equal(text(parts), "⚠ careful");
  ctl.abort();
  await waitEvent(events, "cancel");
  appendResult(req, parts.find((p) => p.type === "tool-call"), "SYNTHETIC_LATE_RESULT");
  await assert.rejects(stream(model, req), /409/);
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

const session = (id, prompt) =>
  ({ ...request(prompt), headers: { ...request([]).headers, "x-opencode-session-id": id } });

test("titles and summaries do not count towards the idle limit", async (t) => {
  const { model, events } = await fixture(t);
  for (const id of ["a", "b", "c"]) await stream(model, session(id, [user("next")]));
  for (const kind of ["title", "compaction"]) await stream(model, request([user("next")], kind));
  for (const id of ["a", "b", "c"]) await stream(model, session(id, [user("next"), assistant("two"), user("next")]));
  assert.equal(events().filter((e) => e === "init").length, 5);
});

test("a fourth idle conversation closes the one that costs least to reload", async (t) => {
  const { model, events } = await fixture(t);
  const inits = () => events().filter((e) => e === "init").length;
  const first = (used) => user(`USED=${used}`);
  const sizes = { a: 500, b: 100, c: 300, d: 50 };
  for (const [id, used] of Object.entries(sizes)) await stream(model, session(id, [first(used)]));
  assert.equal(inits(), 4);
  // "d" is the smallest, but it has just been used.
  for (const id of ["a", "c", "d"]) await stream(model, session(id, [first(sizes[id]), assistant("two"), user("next")]));
  assert.equal(inits(), 4);
  await stream(model, session("b", [first(sizes.b), assistant("two"), user("next")]));
  assert.equal(inits(), 5);
});

test("the idle limit never closes a conversation that is waiting for a tool", async (t) => {
  const { model, events } = await fixture(t);
  const req = { ...session("waiting", [user("TOOL_TEST")]), tools: [read] };
  const call = (await stream(model, req)).find((p) => p.type === "tool-call");
  for (const id of ["a", "b", "c", "d"]) await stream(model, session(id, [user("USED=900")]));
  appendResult(req, call, "SYNTHETIC_OK");
  assert.equal(text(await stream(model, req)), "ok");
  assert.ok(!events().includes("rebuilt"));
});

test("a deleted conversation closes its idle process", async (t) => {
  const { model, events, sdk } = await fixture(t);
  await stream(model, request([user("FIRST_TEST")]));
  sdk.forget("another");
  sdk.forget("session-1");
  await stream(model, request([user("FIRST_TEST"), assistant("one"), user("next")]));
  assert.equal(events().filter((e) => e === "init").length, 2);
});

test("opening a session removes only stale private directories and keeps live ones recent", async (t) => {
  const { model, dir } = await fixture(t);
  const names = ["TMPDIR", "TEMP", "TMP"];
  const saved = names.map((name) => process.env[name]);
  t.after(() => names.forEach((name, i) => {
    if (saved[i] === undefined) delete process.env[name];
    else process.env[name] = saved[i];
  }));
  const tmp = path.join(dir, "t");
  for (const name of names) process.env[name] = tmp;
  const root = path.join(dir, "agy-acp-bridge", "native");
  const schemas = path.join(dir, ".gemini", "antigravity-cli", "mcp");
  const stale = new Date(Date.now() - 8 * 86400000);
  const make = (parent, name, { old = true, signed = false } = {}) => {
    const full = path.join(parent, name);
    fs.mkdirSync(full, { recursive: true });
    if (signed) {
      fs.mkdirSync(path.join(full, ".agents", "agents"), { recursive: true });
      fs.writeFileSync(path.join(full, ".agents", "agents", "agy-acp-bridge-lean.md"), "");
    }
    if (old) fs.utimesSync(full, stale, stale);
    return full;
  };
  const removed = [make(tmp, "agn-aaaaaa", { signed: true }), make(root, "session-aaaaaa"), make(schemas, "agynative0123456789ab")];
  const kept = [make(tmp, "agn-bbbbbb"), make(tmp, "agn-cccccc", { signed: true, old: false }), make(tmp, "unrelated", { signed: true }),
    make(root, "session-cccccc", { old: false }), make(root, "other"),
    make(schemas, "agynativeba9876543210", { old: false }), make(schemas, "opencode")];
  assert.equal(text(await stream(model, request([user("FIRST_TEST")]))), "one");
  assert.deepEqual(removed.filter((p) => fs.existsSync(p)), []);
  assert.deepEqual(kept.filter((p) => !fs.existsSync(p)), []);
  const live = [tmp, root].flatMap((parent) => fs.readdirSync(parent).map((name) => path.join(parent, name)))
    .filter((p) => !kept.includes(p));
  assert.equal(live.length, 2);
  for (const p of live) fs.utimesSync(p, stale, stale);
  assert.equal(text(await stream(model, request([user("FIRST_TEST"), assistant("one"), user("next")]))), "two");
  for (const p of live) assert.ok(Date.now() - fs.statSync(p).mtimeMs < 60000, p);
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
    assert.match(line, /^agy-acp-bridge: native kind=(primary|compaction) reused=(true|false) tools=\d+ prompts=\d+ repeatedLines=\d+ savedBytes=\d+ ms=\d+ calls=\d+ input=\d+ cached=\d+ output=\d+ large=0 rebuilt=false$/);
  }
  assert.match(lines[1], /reused=true tools=2 prompts=1 .* calls=3 input=16397 cached=20091 output=246 /);
  assert.match(lines[2], /kind=compaction reused=false tools=0 prompts=1 repeatedLines=702 savedBytes=[1-9]\d+/);
});

test("nativeMetrics keeps one line per turn across a large result, a rebuild and an interruption", { timeout: 6000 }, async (t) => {
  t.mock.method(console, "error", () => {});
  const large = await fixture(t, {}, { nativeMetrics: true });
  const log = ({ dir }) => fs.readFileSync(path.join(dir, "agy-acp-bridge", "native", "read-metrics.log"), "utf8").trim().split("\n");
  const req = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  const call = (await stream(large.model, req)).find((p) => p.type === "tool-call");
  appendResult(req, call, "x".repeat(12000) + "SYNTHETIC_LATE_RESULT");
  await stream(large.model, req);
  assert.equal(log(large).length, 1);
  assert.match(log(large)[0], /reused=false tools=1 prompts=2 .* calls=2 input=50 cached=200 output=11 large=1 rebuilt=false$/);

  const reloaded = await fixture(t, {}, { nativeMetrics: true });
  await stream(reloaded.model, req);
  assert.match(log(reloaded)[0], /tools=0 prompts=1 .* calls=1 input=30 cached=100 output=10 large=0 rebuilt=true$/);

  const summarized = await fixture(t, {}, { nativeMetrics: true });
  const long = { ...request([user("SLOW_TOOL_TEST")]), tools: [read] };
  appendResult(long, (await stream(summarized.model, long)).find((p) => p.type === "tool-call"), "SYNTHETIC_LATE_RESULT");
  await stream(summarized.model, summary(long));
  assert.equal(log(summarized).length, 2);
  assert.match(log(summarized)[0], /kind=primary reused=false tools=1 prompts=1 .* input=20 cached=100 output=1 .* segment=closed$/);
  assert.match(log(summarized)[1], /kind=compaction reused=true tools=0 prompts=1 .* calls=1 input=30 cached=100 output=10 .* rebuilt=false$/);

  const stopped = await fixture(t, {}, { nativeMetrics: true });
  await stream(stopped.model, { ...request([user("SLOW_TOOL_TEST")]), tools: [read] });
  stopped.sdk.interrupt("session-1", Date.now());
  await stopped.sdk.close();
  assert.equal(log(stopped).length, 1);
  assert.match(log(stopped)[0], /tools=1 prompts=1 .* calls=1 input=20 cached=100 output=1 large=0 rebuilt=false segment=closed$/);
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
    assert.deepEqual(fs.readFileSync(file, "utf8").trim().split("\n"), logs);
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
    const primary = () => fs.readFileSync(file, "utf8").trim().split("\n").filter((entry) => entry.includes("kind=primary"));
    const req = await pendingReads(model);
    const summary = request([user("summary")], "compaction");
    await stream(model, { ...summary, headers: { ...summary.headers, "x-agy-session-id": "another" } });
    assert.deepEqual(primary(), []);
    await stream(model, summary);
    const [first] = primary();
    assert.match(first, /kind=primary .*tools=3 prompts=1 .*liveReads=2 .*wouldSaveBytes=[1-9]\d+ .*segment=compaction/);
    assert.match(first, mode === "adaptive" ? /liveSavedBytes=[1-9]\d+/ : /liveSavedBytes=0/);
    await stream(model, summary);
    assert.deepEqual(primary(), [first]);
    assert.equal(text(await stream(model, req)), "done");
    assert.equal(events().filter((s) => s === "reference").length, mode === "adaptive" ? 1 : 0);
    await sdk.close();
    const lines = primary();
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
  fs.writeFileSync(file, "x".repeat(100000) + "\n");
  assert.equal(text(await stream(model, request([user("FIRST_TEST")]))), "one");
  assert.ok(fs.readFileSync(file, "utf8").endsWith("x\n" + logs[0] + "\n"));
  fs.writeFileSync(file, "x".repeat(1048575));
  assert.equal(text(await stream(model, request([user("FIRST_TEST"), assistant("one"), user("next")]))), "two");
  assert.equal(fs.readFileSync(file, "utf8"), logs[1] + "\n");
  fs.unlinkSync(file);
  fs.mkdirSync(file);
  assert.equal(text(await stream(model, request([user("another")]))), "two");
});

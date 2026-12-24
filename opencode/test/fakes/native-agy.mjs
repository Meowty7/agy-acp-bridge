import { execSync, spawn } from "node:child_process";
import { appendFileSync, readFileSync } from "node:fs";
import { createInterface } from "node:readline";

const log = (tag) => appendFileSync(process.env.NATIVE_TRACE, tag + "\n");
const out = (msg) => process.stdout.write(JSON.stringify({ jsonrpc: "2.0", ...msg }) + "\n");
const reply = (id, result) => out({ id, result });
const sessionId = `test-${process.pid}`;
const update = (sessionUpdate, extra) =>
  out({ method: "session/update", params: { sessionId, update: { sessionUpdate, ...extra } } });
const text = (text) => update("agent_message_chunk", { content: { type: "text", text } });
const pending = new Map();
// OpenCode never stores the step limit note, so the session has to know when it stops applying.
const logLastStep = (text) => {
  if (/last step|MAXIMUM STEPS/.test(text)) log(text.includes("again after the next user message") ? "last-step" : "endless-limit");
};
const tokens = (inputTokens, cachedReadTokens, outputTokens) =>
  ({ inputTokens, cachedReadTokens, outputTokens, totalTokens: inputTokens + cachedReadTokens + outputTokens });
let server, relay, pendingPrompt, cancelled, answered, unsent = [], serial = 0;
function rpc(write, method, params) {
  return new Promise((resolve) => {
    const id = ++serial;
    pending.set(id, resolve);
    write({ jsonrpc: "2.0", id, method, params });
  });
}
function receive(msg) {
  pending.get(msg.id)?.(msg.result);
  pending.delete(msg.id);
}
const mcp = (method, params) => rpc((msg) => relay.stdin.write(JSON.stringify(msg) + "\n"), method, params);
// agy runs this before every model call, in the folder of hooks.json.
function beforeModelCall() {
  if (process.env.NO_HOOKS) return;
  for (const { PreInvocation } of Object.values(JSON.parse(readFileSync(".agents/hooks.json", "utf8")))) {
    for (const { command } of PreInvocation) {
      const { injectSteps = [] } = JSON.parse(execSync(command, { cwd: ".agents", encoding: "utf8" }));
      for (const { systemMessage } of injectSteps) {
        const [intro, ...changes] = systemMessage.systemMessage.split("\n\n");
        log(intro.includes("still applies") ? `update: ${changes.join(" ").replaceAll("\n", " ")}` : "bad-update");
      }
    }
  }
}
async function permission(name, rawInput) {
  const result = await rpc(out, "session/request_permission", {
    sessionId, toolCall: { name, rawInput },
    options: [{ kind: "allow_once", optionId: "yes" }, { kind: "reject_once", optionId: "no" }],
  });
  return result.outcome.optionId === "yes";
}
async function handle({ method, id, params }) {
  if (method === "initialize") {
    log("init");
    if (process.env.HANG_INIT) return;
    reply(id, { protocolVersion: 1 });
  } else if (method === "session/new" && process.env.SIGNED_OUT) {
    out({ id, error: { code: -32000, message: "Authentication required" } });
  } else if (method === "session/new") {
    const system = params._meta?.antigravity?.systemPrompt?.append || "";
    log(system.includes("SYSTEM_MARK") ? "system" : "new");
    const agent = readFileSync(".agents/agents/agy-acp-bridge-lean.md", "utf8");
    if (!agent.includes("\nexcludeDefaultComponents: true\n")) log("agy-prompt");
    [server] = params.mcpServers;
    if (server) {
      const env = Object.fromEntries(server.env.map(({ name, value }) => [name, value]));
      relay = spawn(server.command, server.args, { env: { ...process.env, ...env }, stdio: ["pipe", "pipe", "ignore"] });
      createInterface({ input: relay.stdout }).on("line", (line) => receive(JSON.parse(line)));
      await mcp("initialize", { protocolVersion: "2025-11-25" });
      const { tools } = await mcp("tools/list", {});
      log(tools.some((t) => t.name === "read") ? "read" : "tools");
    }
    reply(id, { sessionId });
  } else if (method === "session/set_model") {
    log(params.modelId === "gemini-4-neon-low" ? "low" : "other");
    reply(id, {});
  } else if (method === "session/cancel") {
    log("cancel");
    // A busy agy can receive the answer to its MCP call before it handles this cancellation.
    if (unsent.length) await new Promise((resolve) => setTimeout(resolve, 20));
    if (process.env.CANCEL_AFTER_ANSWER) await answered;
    cancelled = true;
    for (const call of unsent.splice(0)) update("tool_call", { toolCallId: `call_${++serial}`, kind: "execute", ...call });
    if (pendingPrompt !== undefined && !process.env.HOLD_CANCEL) reply(pendingPrompt, { stopReason: "cancelled", usage: tokens(20, 100, 1) });
  } else if (method === "session/prompt") {
    const input = params.prompt.map((b) => b.text).join("");
    log("prompt");
    if (params.prompt.some((b) => b.type === "image")) log("image");
    if (input.includes("already ran")) log("rebuilt");
    if (input.includes("MID_TURN")) {
      const blocks = params.prompt.map((b) => b.text ?? "IMAGE").join("");
      log(blocks.match(/LATE_RESULT|SECOND_RESULT|IMAGE|MID_TURN/g).join(" "));
    }
    logLastStep(input);
    beforeModelCall();
    if (input.includes("did not run")) log("skipped");
    if (input.includes("SYNTHETIC_LATE_RESULT")) {
      if (input.includes("SLOW_TOOL_TEST") && !input.includes("already ran")) throw new Error("Replayed original task");
      if (input.includes("SECOND_RESULT")) {
        const results = input.match(/SYNTHETIC_LATE_RESULT|SECOND_RESULT/g);
        if (results.join(",") !== "SYNTHETIC_LATE_RESULT,SECOND_RESULT") throw new Error("Wrong result order");
        log("both-results");
      }
      log("late-result");
      update("usage_update", { used: 140, size: 1048576 });
      text("continued");
      reply(id, { stopReason: "end_turn", usage: tokens(30, 100, 10) });
      return;
    }
    if (input.includes("SLOW_TOOL_TEST")) pendingPrompt = id;
    if (Buffer.byteLength(input) > 191000 || input.includes("\uFFFD")) log("truncated");
    if (input.includes("SYSTEM_MARK")) log("duplicated-system");
    if (input.includes("HANG_TEST")) {
      text("pending");
      return;
    }
    // agy 1.6.3 adds the running totals of the prompt to every update.
    const totals = { inputTokens: 0, cachedReadTokens: 0, outputTokens: 0, thoughtTokens: 0 };
    const modelCall = (...added) => {
      Object.keys(totals).forEach((key, i) => { totals[key] += added[i]; });
      update("usage_update", { used: added[0] + added[1] + added[2], size: 1048576, _meta: { antigravity: { turnUsage: { ...totals } } } });
    };
    if (input.includes("CHUNK_USAGE")) {
      const loading = input.includes("Context still loading");
      modelCall(...loading ? [60000, 0, 1, 0] : [50000, 60001, 10, 5]);
      text(loading ? "OK" : "loaded");
      reply(id, { stopReason: "end_turn", usage: totals });
      return;
    }
    if (input.includes("DENY_TEST")) {
      text("⚠ API er");
      text("ror (attempt 1): PERMISSION_DENIED (code 403): PRIVATE_DETAIL\n");
      return;
    }
    if (input.includes("LATE_TEST")) {
      text("partial answer");
      text("⚠ UNAUTHENTICATED (code ");
      text("401): PRIVATE_DETAIL");
      return;
    }
    if (input.includes("QUOTA_TEST")) {
      text("partial answer");
      text("\n⚠ Individual quota");
      text(" reached. PRIVATE_DETAIL to increase your limits. Resets in 3h42m48s.\n");
      reply(id, { stopReason: "end_turn" });
      return;
    }
    if (input.includes("FAIL_TEST")) {
      out({ id, error: { code: -32000, message: "PRIVATE_DETAIL" } });
      return;
    }
    if (input.includes("MULTILINE_TEST")) {
      if (input.includes("SPLIT")) {
        text("⚠ INVALID_ARGUMENT (code 400): PRIVATE_DETAIL\n");
        text("PRIVATE_DETAIL\n");
      } else text("⚠ INVALID_ARGUMENT (code 400): PRIVATE_DETAIL\nPRIVATE_DETAIL\n");
      reply(id, { stopReason: "end_turn" });
      return;
    }
    if (input.includes("MERGED_RETRY")) {
      text("⚠ API error (attempt 1): RESOURCE_EXHAUSTED (code 429): PRIVATE_DETAIL\nrecovered");
      reply(id, { stopReason: "end_turn" });
      return;
    }
    if (input.includes("RATE_TEST") || input.includes("RECOVER_TEST")) {
      const attempts = input.includes("RATE_TEST") ? 3 : input.includes("RETRY_AGAIN") ? 2 : 1;
      for (let i = 1; i <= attempts; i++) {
        text(`⚠ API error (attempt ${i}): RESOURCE_EXHAUSTED (code 429): PRIVATE_DETAIL\n`);
      }
    }
    const metered = input.includes("METER_TOOL_TEST");
    const missing = input.includes("MISSING_USAGE");
    const used = Number(/USED=(\d+)/.exec(input)?.[1] ?? (metered ? 12156 : 121));
    update("usage_update", { used: 0, size: 1048576 });
    if (input.includes("STEP_USAGE")) {
      modelCall(8391, 0, 1181, 1173);
      modelCall(9604, 0, 80, 27);
      const args = { path: "sample.txt" };
      await permission("call_mcp_tool", { ServerName: server.name, ToolName: "read", Arguments: args });
      await mcp("tools/call", { name: "read", arguments: args });
      modelCall(3561, 6149, 37, 34);
      text("ok");
      reply(id, { stopReason: "end_turn", usage: totals });
      return;
    }
    const running = input.includes("SLOW_TOOL_TEST") && { _meta: { antigravity: { turnUsage: tokens(20, 100, 1) } } };
    if (!missing) update("usage_update", { used, size: 1048576, ...running });
    if (input.includes("SERIAL")) {
      // agy sends one MCP call at a time and announces the unsent ones when the prompt is cancelled.
      const call = (path, extra) => ({ status: "failed", name: "call_mcp_tool",
        rawInput: { ServerName: server.name, ToolName: "read", Arguments: { path }, ...extra } });
      unsent = [
        call("foreign.txt", { ServerName: "other" }),
        call("unlisted.txt", { ToolName: "unlisted" }),
        call("malformed.txt", { Arguments: ["malformed.txt"] }),
        { ...call("builtin.txt"), name: "run_command" },
        { ...call("started.txt"), status: "in_progress" },
        call("second.txt"),
      ];
      await mcp("tools/call", { name: "read", arguments: { path: "first.txt" } });
      // Without a cancellation agy starts the next call, and a paused session has to refuse it.
      if (!cancelled && !await permission("call_mcp_tool", unsent.pop().rawInput)) log("refused");
      return;
    }
    if (input.includes("PARALLEL")) {
      const calls = ["first.txt", "second.txt"].map((path) =>
        mcp("tools/call", { name: "read", arguments: { path } }));
      // A ping on the same socket confirms both calls reached the bridge.
      await mcp("ping", {});
      if (input.includes("INTERLEAVE")) {
        text(input.includes("VISIBLE_WARNING") ? "⚠ careful" : "before");
        update("agent_thought_chunk", { content: { type: "text", text: "middle" } });
        if (!input.includes("SLOW_TOOL_TEST")) text("after");
        await permission("call_mcp_tool", { ServerName: server.name, ToolName: "read" });
      }
      if (input.includes("PARKED_ERROR")) {
        text("⚠ INVALID_ARGUMENT (code 400): PRIVATE_DETAIL\n");
        return;
      }
      log("queued");
      const responses = await Promise.all(calls);
      if (input.includes("SLOW_TOOL_TEST")) return;
      if (responses[1].content[0].text.includes("disabled")) {
        log("disabled");
        text("partial");
        reply(id, { stopReason: "end_turn", usage: tokens(20, 100, 1) });
        return;
      }
      text(responses.every((r) => r.content[0].text === "ok") ? "done" : "bad");
    } else if (input.includes("LIVE_READS")) {
      for (let i = 0; i < 3; i++) {
        const args = { path: "sample.txt", offset: 1, limit: i ? 3 : 2 };
        if (i === 1 && input.includes("DROP_OCCUPANCY")) {
          update("usage_update", { used: 800, size: 1048576 });
          update("usage_update", { used: input.includes("DROP_OCCUPANCY_ZERO") ? 0 : 500, size: 1048576 });
          // Confirm the preceding stdio updates arrived before using the MCP channel.
          if (!await permission("call_mcp_tool", { ServerName: server.name, ToolName: "read", Arguments: args })) {
            throw new Error("Second read denied");
          }
        }
        const result = await mcp("tools/call", { name: "read", arguments: args });
        const body = result.content[0].text;
        log(body.includes("unchanged from earlier read") ? "reference" :
          /^1: .+\n2: .+/.test(body) ? "full" : "missing-lines");
        if (i === 1 && !body.includes("3: NEW_LINE")) log("missing-tail");
      }
      text("done");
    } else if (input.includes("PARK_TEST")) {
      const value = await mcp("tools/call", { name: "shell", arguments: { command: "sleep 30", description: "Wait for cancellation" } });
      log(value ? "unexpected-resume" : "cancelled-rpc");
      text("unexpected");
    } else if (server && input.includes("TOOL_TEST")) {
      if (input.includes("WARN_TOOL_TEST")) text("⚠ careful");
      const args = { path: "sample.txt" };
      if (await permission("run_command", {})) log("unsafe");
      if (await permission("call_mcp_tool", { ServerName: "other", ToolName: "read" })) log("unsafe");
      if (await permission("call_mcp_tool", { ServerName: server.name, ToolName: "unlisted" })) log("unsafe");
      if (!await permission("call_mcp_tool", { ServerName: server.name, ToolName: "read", Arguments: args })) {
        text("denied");
      } else {
        answered = mcp("tools/call", { name: "read", arguments: args });
        const result = await answered;
        beforeModelCall();
        if (input.includes("SLOW_TOOL_TEST") && result?.isError) return;
        // A rejected MCP call can arrive before session/cancel on the separate ACP pipe.
        if (!result && input.includes("WARN_TOOL_TEST")) return;
        log(result.content.some((p) => p.type === "image") ? "tool-image" : "tool-result");
        logLastStep(result.content.map((p) => p.text).join(""));
        if (input.includes("EAGER")) {
          text("checking");
          await permission("call_mcp_tool", { ServerName: server.name, ToolName: "read", Arguments: args });
          const again = await mcp("tools/call", { name: "read", arguments: args });
          log(again.isError ? "disabled" : "second-result");
        }
        if (input.includes("RETRY_AGAIN")) {
          text("⚠ API error (attempt 1): RESOURCE_EXHAUSTED (code 429): PRIVATE_DETAIL\n");
        }
        if (metered) {
          if (!missing) update("usage_update", { used: 12260, size: 1048576 });
          const second = { path: "second.txt" };
          if (!await permission("call_mcp_tool", { ServerName: server.name, ToolName: "read", Arguments: second })) {
            throw new Error("Second read denied");
          }
          const next = await mcp("tools/call", { name: "read", arguments: second });
          if (next?.isError || next?.content[0]?.text !== "SYNTHETIC_OK") throw new Error("Wrong second result");
          if (!missing) update("usage_update", { used: 12318, size: 1048576 });
        }
        if (input.includes("REVOKE_TOOL_TEST")) {
          if (await permission("call_mcp_tool", { ServerName: server.name, ToolName: "read" })) log("unsafe");
          const retry = await mcp("tools/call", { name: "read", arguments: args });
          if (retry && !retry.isError) log("unsafe");
        }
        text(result.content[0].text.includes("SYNTHETIC_OK") ? "ok" : "bad");
      }
    } else {
      update("agent_thought_chunk", { content: { type: "text", text: "thinking" } });
      text(input.includes("FIRST_TEST") ? "one" : "two");
    }
    const usage = metered
      ? { inputTokens: 16397, cachedReadTokens: 20091, outputTokens: 246, thoughtTokens: 134, totalTokens: 36734 }
      : { inputTokens: 20, cachedReadTokens: 100, outputTokens: 1 };
    if (input.includes("PARTIAL_USAGE")) {
      delete usage.outputTokens;
      delete usage.inputTokens;
      usage.cachedReadTokens = -1;
    }
    reply(id, { stopReason: "end_turn", usage });
  } else if (id !== undefined) reply(id, {});
}
const lines = createInterface({ input: process.stdin });
lines.on("line", (line) => {
  const msg = JSON.parse(line);
  if (!msg.method) receive(msg);
  else handle(msg).catch(() => process.exit(1));
});
lines.on("close", () => { relay?.stdin.end(); process.exit(0); });

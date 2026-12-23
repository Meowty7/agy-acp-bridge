import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { createRequire } from "node:module";
import { createInterface } from "node:readline";
import { setTimeout as delay } from "node:timers/promises";
import { Model, Plugin, Provider } from "@opencode/plugin";
import { createNative } from "./native/index.mjs";

const require = createRequire(import.meta.url);
const { ensureBinary } = require("../bin/agy-acp-bridge.js");

const MODELS = [
  { id: "gemini-4-neon", name: "Gemini 4 Neon", context: 1000000, effort: ["low", "medium", "high", "xhigh"] },
  { id: "gemini-4-carbon", name: "Gemini 4 Carbon", context: 1000000, effort: ["low", "medium", "high"] },
  { id: "gemini-4-hydrogen", name: "Gemini 4 Hydrogen", context: 1000000, effort: ["low", "medium", "high", "xhigh"] },
  { id: "gemini-helium", name: "Gemini Helium", context: 1000000, effort: ["low", "medium", "high", "xhigh"] },
  { id: "claude-opus-5-5", name: "Claude Opus 5.5", context: 200000, effort: ["low", "medium", "high"] },
  { id: "claude-sonnet-5-5", name: "Claude Sonnet 5.5", context: 200000, effort: ["low", "medium", "high"] },
  { id: "gemini-pro-orchestrator", name: "Orchestrator (Carbon)", context: 1000000 },
  { id: "gemini-pro-orchestrator-argon", name: "Orchestrator (Argon)", context: 1000000 },
  { id: "gemini-pro-orchestrator-neon", name: "Orchestrator (Neon)", context: 1000000 },
];

const REQUEST_KINDS = new Set(["primary", "compaction", "title", "generate"]);

function defaultTokenFile() {
  const base = process.env.XDG_CONFIG_HOME || path.join(os.homedir(), ".config");
  return process.env.AGY_PROXY_TOKEN_FILE || path.join(base, "agy-proxy", "token");
}

async function isBridge(baseURL) {
  try {
    const res = await fetch(`${baseURL}/v1/chat/completions`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: "{}",
      redirect: "error",
      signal: AbortSignal.timeout(1000),
    });
    return res.status === 401 && (await res.json()).error?.message === "missing or wrong bearer token";
  } catch {
    return false;
  }
}

// A failed request or an unexpected answer means "not verified"; callers report it.
async function verifyBridge(baseURL, apiKey) {
  try {
    const challenge = crypto.randomBytes(32).toString("hex");
    const res = await fetch(`${baseURL}/health`, {
      headers: { "X-Agy-Bridge-Challenge": challenge },
      redirect: "error",
      signal: AbortSignal.timeout(3000),
    });
    const proof = (await res.json())?.proof;
    const expected = crypto.createHmac("sha256", apiKey).update(`agy-acp-bridge/health/v1:${challenge}`).digest();
    return res.ok && typeof proof === "string" && /^[0-9a-f]{64}$/.test(proof)
      && crypto.timingSafeEqual(Buffer.from(proof, "hex"), expected);
  } catch {
    return false;
  }
}

function readToken(tokenFile) {
  try {
    return fs.readFileSync(tokenFile, "utf8").trim();
  } catch (err) {
    if (err.code === "ENOENT") return "";
    throw new Error(`agy-acp-bridge: cannot read the token file ${tokenFile}: ${err.message}`);
  }
}

// The bridge logs to stderr for as long as it runs. Keep draining it, holding only the
// last few lines so a failed start can explain itself.
function stderrTail(child, secret, max = 2000) {
  let tail = "";
  child.stderr.setEncoding("utf8");
  child.stderr.on("data", (chunk) => {
    tail = (tail + chunk).slice(-max);
  });
  return () => tail.split(secret).join("[token]").trim();
}

async function waitForPort(child, tail) {
  const lines = createInterface({ input: child.stdout });
  try {
    const port = await Promise.race([
      once(lines, "line").then(([line]) => /^[0-9]+$/.test(line) ? Number(line) : 0),
      once(lines, "close").then(() => 0),
      delay(15000, 0, { ref: false }),
    ]);
    if (port < 1 || port > 65535) {
      // stderr closes only after its last line has been delivered; the exit event can come first.
      if (!child.stderr.closed) {
        await Promise.race([once(child.stderr, "close").catch(() => {}), delay(1000, undefined, { ref: false })]);
      }
      const status = child.exitCode ?? child.signalCode;
      const why = tail();
      throw new Error(
        `agy-acp-bridge did not report its listening port` +
          (status !== null ? ` (exited with ${status})` : "") +
          (why ? `: ${why}` : ""),
      );
    }
    return port;
  } finally {
    lines.close();
  }
}

async function stopBridge(child) {
  if (child.exitCode !== null || child.signalCode !== null || !child.pid) return;
  const exited = once(child, "exit");
  child.stdin.destroy();
  const within = (ms) => Promise.race([exited.then(() => true), delay(ms, false, { ref: false })]);
  if (await within(7000)) return;
  child.kill("SIGTERM");
  if (await within(3000)) return;
  child.kill("SIGKILL");
  if (!await within(3000)) console.error(`agy-acp-bridge: process ${child.pid} did not exit after SIGKILL`);
}

function buildModels(providerID) {
  return MODELS.map((m) => {
    const base = Model.Info.default(providerID, Model.ID.make(m.id));
    const capabilities = {
      ...base.capabilities,
      tools: true,
      input: ["text", "image"],
      output: ["text"],
    };
    return {
      ...base,
      name: m.name,
      modelID: m.effort ? `${m.id}-medium` : m.id,
      capabilities,
      variants: (m.effort ?? []).map((id) => ({ id, body: { reasoning_effort: id } })),
      limit: { context: m.context, output: 65536 },
    };
  });
}

// OpenCode can interrupt a tool after its model stream has already finished.
async function watchInterruptions(events, sdk, signal) {
  const types = ["session.execution.interrupted", "session.execution.failed", "session.deleted"];
  for await (const event of events.subscribe({ types, signal })) {
    if (event.type === "session.deleted") sdk.forget(event.data.sessionID);
    else sdk.interrupt(event.data.sessionID, event.created);
  }
}

export default Plugin.define({
  id: "agy-acp-bridge",
  async setup(ctx) {
    const opts = ctx.options ?? {};
    if (opts.native !== undefined && typeof opts.native !== "boolean") {
      throw new Error("agy-acp-bridge: native must be a boolean");
    }
    // Preserve HTTP-specific configurations from releases before the default changed.
    const httpOptions = ["port", "tokenFile", "turnHandling", "hooksOnly"].some((k) => opts[k] !== undefined);
    const native = opts.native ?? !httpOptions;
    const providerKey = typeof opts.providerID === "string" && opts.providerID ? opts.providerID
      : native ? "antigravity-native" : "antigravity";
    const providerID = Provider.ID.make(providerKey);

    if ((native || opts.turnHandling === true) && ctx.session?.hook) {
      await ctx.session.hook(
        "model.request",
        (event) => {
          if (!event.headers || !REQUEST_KINDS.has(event.kind)) return;
          event.headers["X-Agy-Request-Kind"] = event.kind;
          if (native) {
            if (event.sessionID) event.headers["X-Agy-Session-ID"] = event.sessionID;
            if (event.model?.variant) event.headers["X-Agy-Effort"] = event.model.variant;
          } else event.headers["X-Agy-Structured-Errors"] = "1";
        },
        { providerID },
      );
      await ctx.session.hook(
        "retry",
        (event) => {
          const message = event.error?.message;
          if (typeof message === "string" && message.startsWith("AGY_BRIDGE: ")) {
            event.decision = { retry: false };
          }
        },
        { providerID },
      );
    }
    if (native) {
      const pkg = "@meowty7/agy-acp-bridge";
      const { nativeCompactionModel } = opts;
      if (nativeCompactionModel !== undefined && !MODELS.some((m) => m.effort
        ? m.effort.some((effort) => `${m.id}-${effort}` === nativeCompactionModel)
        : m.id === nativeCompactionModel)) {
        throw new Error("agy-acp-bridge: nativeCompactionModel must be a supported ACP model ID");
      }
      // OpenCode 2.5.1 caches SDKs and models across plugin reloads, even after cleanup.
      const sdkInstance = crypto.randomUUID();
      const sdk = createNative({
        provider: providerKey, nativeIdleMinutes: opts.nativeIdleMinutes, nativeCompactionModel,
        nativeCompactReads: opts.nativeCompactReads === true, nativeMetrics: opts.nativeMetrics === true,
        nativeReadDedup: opts.nativeReadDedup,
      });
      await ctx.aisdk.hook("sdk", (event) => {
        if (event.package === pkg) event.sdk = sdk;
      }, { providerID });
      await ctx.provider.transform((editor) => {
        if (editor.get(providerID) && opts.override !== true) return;
        if (editor.get(providerID)) editor.remove(providerID);
        editor.add({
          info: {
            ...Provider.Info.empty(providerID),
            name: "Antigravity Native",
            activation: "enabled",
            package: `aisdk:${pkg}`,
            settings: { agySdkInstance: sdkInstance },
          },
          models: buildModels(providerID),
        });
      });
      const watcher = new AbortController();
      if (ctx.event?.subscribe) {
        watchInterruptions(ctx.event, sdk, watcher.signal).catch(() => {
          if (!watcher.signal.aborted) console.warn("agy-acp-bridge: interruption subscription ended");
        });
      }
      return () => {
        watcher.abort();
        return sdk.close();
      };
    }
    // OpenCode can load manual providers after plugin setup.
    if (opts.hooksOnly === true) return;

    const tokenFile = typeof opts.tokenFile === "string" && opts.tokenFile ? opts.tokenFile : defaultTokenFile();
    if (opts.port !== undefined && (!Number.isInteger(opts.port) || opts.port < 1 || opts.port > 65535)) {
      throw new Error("agy-acp-bridge: port must be an integer between 1 and 65535");
    }
    if (opts.override !== true) {
      const { data } = await ctx.provider.list();
      if (data.some((provider) => provider.id === providerID)) return;
    }

    let baseURL = `http://127.0.0.1:${opts.port ?? 8789}`;
    let apiKey = "";
    let child = null;

    if (await isBridge(baseURL)) {
      apiKey = process.env.AGY_PROXY_TOKEN || readToken(tokenFile);
      if (!apiKey || !await verifyBridge(baseURL, apiKey)) {
        throw new Error(`Cannot verify the ACP bridge at ${baseURL}; check the token and use bridge v0.3.0 or later`);
      }
    } else {
      apiKey = crypto.randomBytes(24).toString("hex");
      const binary = await ensureBinary();
      child = spawn(binary, ["--watch-stdin"], {
        stdio: ["pipe", "pipe", "pipe"],
        windowsHide: true,
        env: {
          ...process.env,
          AGY_PROXY_BACKEND: "acp",
          AGY_PROXY_HOST: "127.0.0.1",
          AGY_PROXY_PORT: String(opts.port ?? 0),
          AGY_PROXY_TOKEN: apiKey,
        },
      });
    }

    try {
      if (child) {
        const tail = stderrTail(child, apiKey);
        await once(child, "spawn");
        baseURL = `http://127.0.0.1:${await waitForPort(child, tail)}`;
        if (!await verifyBridge(baseURL, apiKey)) {
          const why = tail();
          throw new Error(`Cannot verify the managed bridge at ${baseURL}` + (why ? `: ${why}` : ""));
        }
      }
      const models = buildModels(providerID);
      await ctx.provider.transform((editor) => {
        if (editor.get(providerID) && opts.override !== true) return;
        if (editor.get(providerID)) editor.remove(providerID);
        editor.add({
          info: {
            ...Provider.Info.empty(providerID),
            name: "Antigravity",
            activation: "enabled",
            package: "@opencode/ai/providers/openai-compatible",
            settings: { baseURL: `${baseURL}/v1`, apiKey },
          },
          models,
        });
      });
    } catch (err) {
      if (child) await stopBridge(child);
      throw err;
    }
    if (child) return () => stopBridge(child);
  },
});

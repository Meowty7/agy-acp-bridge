import { spawn } from "node:child_process";
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readdirSync, rmSync, utimesSync, writeFileSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { openMcp } from "./mcp.mjs";

const agent = "agy-acp-bridge-lean";

// agy takes a system prompt only when a session opens. A later change waits in a file for this
// hook, which agy runs before every model call. The file is gone once the model has the change.
const updateHook = process.platform === "win32"
  ? "if exist update.json (type update.json & del update.json) else (echo {})"
  : "cat update.json 2>/dev/null && rm update.json || echo '{}'";

export class BridgeError extends Error {
  constructor(status = 502, message = status === 401
    ? "Sign in to Antigravity again: run agy in a terminal." : "agy ACP request failed") {
    super(`AGY_BRIDGE: ${status} ${message}`);
  }
}

const day = 86400000;

// A host that was killed leaves its private directories behind. Live sessions refresh theirs
// daily, and a week also covers a suspended laptop. A failure here must not affect the turn.
function removeStale(parent, pattern, marker = "") {
  let names = [];
  try { names = readdirSync(parent).filter((name) => pattern.test(name)); } catch {}
  for (const name of names) {
    const path = join(parent, name);
    try {
      const stat = lstatSync(path);
      const own = stat.isDirectory() && stat.uid === (process.getuid?.() ?? stat.uid);
      if (own && Date.now() - stat.mtimeMs > 7 * day && existsSync(join(path, marker))) {
        rmSync(path, { recursive: true, force: true });
      }
    } catch {}
  }
}

function permission(params, server, tools) {
  const { name, rawInput } = params.toolCall ?? {};
  const allowed = server && tools.some((tool) =>
    name === `mcp_${server.name}_${tool.name}` ||
    (name === "call_mcp_tool" && rawInput?.ServerName === server.name && rawInput.ToolName === tool.name));
  const choice = params.options?.find((o) => o.kind === (allowed ? "allow_once" : "reject_once"));
  return { outcome: choice ? { outcome: "selected", optionId: choice.optionId } : { outcome: "cancelled" } };
}

// Each process owns exactly one session. Closing stdin also ends agy if the host exits.
export class Acp {
  serial = 0;
  pending = new Map();

  constructor({ command = "agy", args, env = process.env }, callbacks) {
    this.command = command;
    this.args = args ?? ["acp", "--agent", agent, "--include-default-customizations=false"];
    if (!args && env.AGY_PROXY_AGY_TELEMETRY === "off") this.args.push("--disable-telemetry");
    this.env = { ...env };
    delete this.env.AGY_PROXY_TOKEN;
    this.callbacks = callbacks;
  }

  async open(modelId, system, tools) {
    const home = this.env.HOME || homedir();
    const cache = this.env.XDG_CACHE_HOME || join(home, ".cache");
    const root = join(cache, "agy-acp-bridge", "native");
    const slots = join(home, ".gemini", "antigravity-cli", "mcp");
    removeStale(tmpdir(), /^agn-\w{6}$/, join(".agents", "agents", `${agent}.md`));
    removeStale(root, /^session-\w{6}$/);
    removeStale(slots, /^agynative[0-9a-f]{12}$/);
    this.directory = mkdtempSync(join(tmpdir(), "agn-"));
    const settings = join(this.directory, ".agents");
    const agents = join(settings, "agents");
    mkdirSync(agents, { recursive: true, mode: 0o700 });
    // By default agy adds the user's global skills and instructions for tools that OpenCode does not offer.
    writeFileSync(join(agents, `${agent}.md`),
      `---\nname: ${agent}\ndescription: Assistant using client tools\nmainAgent: true\nsubagent: false\n` +
      "tools: []\nexcludeDefaultComponents: true\n---\n\nFollow the client's instructions and the conversation. " +
      "Never bypass access controls, permission checks, sandboxes or CAPTCHAs: report the block and stop.\n",
      { mode: 0o600 });
    writeFileSync(join(settings, "hooks.json"), JSON.stringify({
      "system-prompt": { PreInvocation: [{ type: "command", command: updateHook, timeout: 10 }] },
    }), { mode: 0o600 });
    this.updateFile = join(settings, "update.json");
    this.updateSystem("");
    mkdirSync(root, { mode: 0o700, recursive: true });
    const cwd = this.cwd = mkdtempSync(join(root, "session-"));
    this.tools = tools;
    if (tools.length) {
      this.opening = openMcp({
        directory: this.directory, tools,
        onCall: this.callbacks.onCall, onDisconnect: this.callbacks.onFailure,
      });
      this.mcp = await this.opening;
      if (this.closing) throw new BridgeError();
      const slot = this.mcp.server.name;
      const schemas = join(slots, slot);
      if (existsSync(schemas)) throw new BridgeError(409, "MCP slot already exists");
      this.schemas = schemas;
      system += `\n\nUse only OpenCode tools via call_mcp_tool with ServerName "${slot}". ` +
        "Use these exact ToolName values and JSON schemas for Arguments:\n" +
        tools.map((t) => `${t.name}: ${JSON.stringify(t.inputSchema)}`).join("\n");
    }
    const child = this.child = spawn(this.command, this.args, {
      cwd: this.directory, env: this.env, windowsHide: true, stdio: ["pipe", "pipe", "ignore"],
    });
    const fail = () => { if (!this.closing) this.callbacks.onFailure(); };
    this.exited = new Promise((resolve) => child.once("close", resolve));
    child.on("error", fail);
    child.on("exit", fail);
    child.stdin.on("error", fail);
    child.stdout.on("error", fail);
    createInterface({ input: child.stdout }).on("line", (line) => {
      if (this.closing) return;
      try {
        this.receive(JSON.parse(line));
      } catch {
        fail();
      }
    }).on("error", fail);
    await this.rpc("initialize", {
      protocolVersion: 1,
      clientCapabilities: { fs: { readTextFile: false, writeTextFile: false }, terminal: false },
    });
    const result = await this.rpc("session/new", {
      cwd, mcpServers: this.mcp ? [this.mcp.server] : [],
      _meta: { antigravity: { systemPrompt: { append: system } } },
    });
    if (!result?.sessionId) throw new BridgeError();
    this.id = result.sessionId;
    if (result.models?.currentModelId !== modelId) {
      await this.rpc("session/set_model", { sessionId: this.id, modelId });
    }
  }

  updateSystem(text) {
    const update = text ? { injectSteps: [{ systemMessage: { systemMessage: text } }] } : {};
    writeFileSync(this.updateFile, JSON.stringify(update), { mode: 0o600 });
  }

  get updateSent() {
    return !existsSync(this.updateFile);
  }

  write(message) {
    this.child.stdin.write(JSON.stringify({ jsonrpc: "2.0", ...message }) + "\n");
  }

  rpc(method, params) {
    return new Promise((resolve, reject) => {
      if (this.closing) return reject(new BridgeError());
      const id = ++this.serial;
      this.pending.set(id, { resolve, reject, method });
      this.write({ id, method, params });
    });
  }

  receive({ method, params, id, error, result }) {
    if (!method) {
      const call = this.pending.get(id);
      this.pending.delete(id);
      // Other failures can share the ACP code for a missing sign-in.
      const signedOut = error?.code === -32000 && /^authentication required/i.test(error.message);
      if (error) call?.reject(new BridgeError(signedOut ? 401 : 502));
      else call?.resolve(result);
      return;
    }
    const own = this.id && params?.sessionId === this.id;
    if (method === "session/update" && own) this.callbacks.onUpdate(params.update);
    if (id === undefined) return;
    if (method === "session/request_permission") {
      const server = own && this.callbacks.canCall() && this.mcp?.server;
      this.write({ id, result: permission(params, server, this.tools) });
    } else {
      this.write({ id, error: { code: -32601, message: "Method not found" } });
    }
  }

  close() {
    return this.closing ??= this.dispose();
  }

  // Other instances take private directories for leftovers when they stop changing.
  refresh() {
    const now = Date.now();
    for (const path of [this.schemas, this.cwd, this.directory]) {
      try {
        if (path && now - lstatSync(path).mtimeMs > day) utimesSync(path, now / 1000, now / 1000);
      } catch {}
    }
  }

  cancelPrompt() {
    for (const call of this.pending.values()) {
      if (call.method !== "session/prompt" || call.cancelled) continue;
      call.cancelled = true;
      this.write({ method: "session/cancel", params: { sessionId: this.id } });
    }
  }

  async dispose() {
    const mcp = await this.opening?.catch(() => undefined);
    if (this.child?.stdin.writable) {
      this.cancelPrompt();
      this.child.stdin.end();
    }
    for (const call of this.pending.values()) call.reject(new BridgeError());
    this.pending.clear();
    mcp?.close();
    if (this.child) {
      const kill = setTimeout(() => this.child.kill("SIGKILL"), 1500);
      await this.exited;
      clearTimeout(kill);
    }
    for (const path of [this.schemas, this.cwd, this.directory]) {
      if (path) rmSync(path, { recursive: true, force: true, maxRetries: 2 });
    }
  }
}

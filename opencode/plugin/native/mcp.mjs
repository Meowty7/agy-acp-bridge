import { execFile } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import net from "node:net";
import path from "node:path";
import readline from "node:readline";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const SOCKET_ENV = "AGY_NATIVE_SOCKET";
const CAPABILITY_ENV = "AGY_NATIVE_CAPABILITY";
const SERVER_NAME = "opencode";
const SERVER_VERSION = "1.0.0";

const relayPath = fileURLToPath(new URL("./relay.mjs", import.meta.url));

// OpenCode embeds Bun, and BUN_BE_BUN makes its executable run the relay instead of the CLI.
// An upgrade can delete the running version, so check it for every session. By then the
// one on PATH is the new version. Use Node when neither can run the relay.
async function relayRuntime() {
  for (const command of process.versions.bun ? [process.execPath, onPath("opencode")] : []) {
    try {
      const env = { ...process.env, BUN_BE_BUN: "1" };
      await promisify(execFile)(command, ["--revision"], { env, timeout: 5000, windowsHide: true });
      return { command, env: [{ name: "BUN_BE_BUN", value: "1" }] };
    } catch {}
  }
  return { command: onPath("node"), env: [] };
}

// agy wrappers can reset PATH, so look commands up before starting agy.
function onPath(command) {
  const name = process.platform === "win32" ? `${command}.exe` : command;
  for (const dir of (process.env.PATH ?? "").split(path.delimiter)) {
    if (!path.isAbsolute(dir)) continue;
    const candidate = path.join(dir, name);
    try {
      if (!fs.statSync(candidate, { throwIfNoEntry: false })?.isFile()) continue;
      fs.accessSync(candidate, fs.constants.X_OK);
      return candidate;
    } catch {
      // Skip inaccessible entries, as an executable lookup would.
    }
  }
  return command; // Some wrappers supply their own Node installation.
}

function endpointFor(directory, name) {
  if (process.platform === "win32") return "\\\\.\\pipe\\" + name;
  return path.join(directory, "mcp.sock");
}

export async function openMcp({ directory, tools, onCall, onDisconnect }) {
  // agy stores schemas by server name across processes, including other bridge instances.
  const name = "agynative" + crypto.randomBytes(6).toString("hex");
  const endpoint = endpointFor(directory, name);
  const capability = crypto.randomBytes(32).toString("hex");
  const runtime = await relayRuntime();

  const inflight = new Map();
  const sockets = new Set();
  let closed = false;
  let disconnected = false;

  const respond = (socket, msg) => {
    if (!socket.writable || socket.destroyed) return;
    try {
      socket.write(JSON.stringify(msg) + "\n");
    } catch {
      // the relay went away; there is nothing left to answer
    }
  };

  async function handleRequest(socket, msg) {
    const { id, method } = msg;
    const params = msg.params ?? {};
    switch (method) {
      case "initialize": {
        let version = params.protocolVersion;
        if (!version) version = "2025-03-26";
        respond(socket, {
          jsonrpc: "2.0",
          id,
          result: {
            protocolVersion: version,
            capabilities: { tools: {} },
            serverInfo: { name: SERVER_NAME, version: SERVER_VERSION },
          },
        });
        return;
      }
      case "ping":
        respond(socket, { jsonrpc: "2.0", id, result: {} });
        return;
      case "tools/list":
        respond(socket, {
          jsonrpc: "2.0",
          id,
          result: { tools },
        });
        return;
      case "tools/call": {
        const toolName = params.name;
        if (!tools.some((tool) => tool.name === toolName)) {
          respond(socket, { jsonrpc: "2.0", id, error: { code: -32602, message: `unknown tool: ${toolName}` } });
          return;
        }
        const callArgs = params.arguments === undefined ? {} : params.arguments;
        if (callArgs === null || typeof callArgs !== "object" || Array.isArray(callArgs)) {
          respond(socket, { jsonrpc: "2.0", id, error: { code: -32602, message: "arguments must be an object" } });
          return;
        }
        if (inflight.has(id)) {
          respond(socket, { jsonrpc: "2.0", id, error: { code: -32600, message: "duplicate request" } });
          return;
        }
        const controller = new AbortController();
        inflight.set(id, controller);
        try {
          const result = await onCall({ name: toolName, args: callArgs, signal: controller.signal });
          respond(socket, { jsonrpc: "2.0", id, result });
        } catch {
          if (controller.signal.aborted) {
            respond(socket, { jsonrpc: "2.0", id, error: { code: -32800, message: "request cancelled" } });
          } else {
            respond(socket, {
              jsonrpc: "2.0",
              id,
              error: { code: -32603, message: "tool call failed" },
            });
          }
        } finally {
          inflight.delete(id);
        }
        return;
      }
      default:
        // server/discover and anything else: the Go proxy answers these method-not-found.
        respond(socket, { jsonrpc: "2.0", id, error: { code: -32601, message: "method not found" } });
    }
  }

  function handleNotification(msg) {
    if (msg.method === "notifications/cancelled") {
      const requestId = msg.params && msg.params.requestId;
      if (requestId !== undefined) inflight.get(requestId)?.abort();
    }
    // notifications/initialized and the rest need no answer.
  }

  const server = net.createServer((socket) => {
    if (closed) {
      socket.destroy();
      return;
    }
    sockets.add(socket);
    let authed = false;

    const lines = readline.createInterface({ input: socket, crlfDelay: Infinity });
    lines.on("error", () => socket.destroy());
    lines.on("line", (line) => {
      if (closed || socket.destroyed) return;
      const text = line.trim();
      if (!text) return;
      if (!authed) {
        // First line is the capability; a mismatched one closes the connection immediately.
        if (text !== capability) {
          socket.destroy();
          return;
        }
        authed = true;
        return;
      }
      let msg;
      try {
        msg = JSON.parse(text);
      } catch {
        return;
      }
      if (msg == null || typeof msg !== "object") return;
      if (msg.id === undefined) handleNotification(msg);
      else handleRequest(socket, msg).catch(() => {});
    });

    socket.on("close", () => {
      sockets.delete(socket);
      if (authed && !closed && !disconnected) {
        disconnected = true;
        try {
          onDisconnect();
        } catch {
          // the session is already gone; nothing to do
        }
      }
    });
    socket.on("error", () => {});
  });

  await new Promise((resolve, reject) => {
    const fail = (err) => reject(err);
    server.once("error", fail);
    server.listen(endpoint, () => {
      server.off("error", fail);
      server.on("error", () => {});
      resolve();
    });
  });
  if (process.platform !== "win32") {
    try {
      fs.chmodSync(endpoint, 0o600);
    } catch {
      // the directory is already 0700; mode tightening is best-effort
    }
  }

  const close = () => {
    if (closed) return;
    closed = true;
    for (const controller of inflight.values()) controller.abort();
    inflight.clear();
    for (const socket of sockets) socket.destroy();
    sockets.clear();
    server.close();
    if (process.platform !== "win32") {
      try {
        fs.unlinkSync(endpoint);
      } catch {
        // already gone
      }
    }
  };

  return {
    server: {
      name,
      command: runtime.command,
      args: [relayPath],
      env: [
        { name: SOCKET_ENV, value: endpoint },
        { name: CAPABILITY_ENV, value: capability },
        ...runtime.env,
      ],
    },
    close,
  };
}

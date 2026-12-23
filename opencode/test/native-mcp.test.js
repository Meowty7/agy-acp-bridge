"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const readline = require("node:readline");
const { spawn } = require("node:child_process");
const { test } = require("node:test");

const mcpModule = import("../plugin/native/mcp.mjs");
const RELAY = path.join(__dirname, "..", "plugin", "native", "relay.mjs");
const SOCKET_ENV = "AGY_NATIVE_SOCKET";
const CAPABILITY_ENV = "AGY_NATIVE_CAPABILITY";

function tmpdir() {
  return fs.mkdtempSync(path.join(os.tmpdir(), "agy-native-"));
}

function deferred() {
  let resolve;
  const promise = new Promise((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

function envObject(entries) {
  const env = { ...process.env };
  for (const entry of entries) env[entry.name] = entry.value;
  return env;
}

function socketValue(server) {
  return server.env.find((entry) => entry.name === SOCKET_ENV).value;
}

function capabilityValue(server) {
  return server.env.find((entry) => entry.name === CAPABILITY_ENV).value;
}

// A live relay driven exactly as agy drives it: `command` + `args` + `env` from the entry.
function relayClient(server, env = {}) {
  const child = spawn(server.command, server.args, {
    stdio: ["pipe", "pipe", "pipe"], env: { ...envObject(server.env), ...env },
  });
  const responses = new Map();
  const waiters = new Map();
  let nextId = 0;
  const lines = readline.createInterface({ input: child.stdout, crlfDelay: Infinity });
  lines.on("line", (line) => {
    let msg;
    try {
      msg = JSON.parse(line);
    } catch {
      return;
    }
    if (msg.id === undefined) return;
    const key = String(msg.id);
    if (waiters.has(key)) {
      waiters.get(key)(msg);
      waiters.delete(key);
    }
    responses.set(key, msg);
  });
  const send = (method, params) => {
    const id = ++nextId;
    child.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, params: params ?? {} }) + "\n");
    return id;
  };
  const wait = (id) => {
    if (responses.has(String(id))) return Promise.resolve(responses.get(String(id)));
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error(`no response for request ${id}`)), 5000);
      waiters.set(String(id), (msg) => {
        clearTimeout(timer);
        resolve(msg);
      });
    });
  };
  return {
    child,
    send,
    wait,
    call: (method, params) => wait(send(method, params)),
    notify: (method, params) => child.stdin.write(JSON.stringify({ jsonrpc: "2.0", method, params: params ?? {} }) + "\n"),
    end: () => child.stdin.end(),
    kill: (signal = "SIGKILL") => child.kill(signal),
    exited: () => new Promise((resolve) => child.on("exit", (code, signal) => resolve({ code, signal }))),
  };
}

async function opened(tools, onCall, onDisconnect) {
  const { openMcp } = await mcpModule;
  const directory = tmpdir();
  const { server, close } = await openMcp({ directory, tools, onCall, onDisconnect: onDisconnect ?? (() => {}) });
  return { directory, server, close };
}

// Makes this process look like OpenCode running from the given executable.
function actAsOpenCode(t, execPath, PATH) {
  const saved = { versions: process.versions, execPath: process.execPath, PATH: process.env.PATH };
  const set = ({ versions, execPath, PATH }) => {
    for (const [key, value] of Object.entries({ versions, execPath })) {
      Object.defineProperty(process, key, { value, configurable: true, enumerable: true, writable: true });
    }
    process.env.PATH = PATH;
  };
  set({ versions: { ...process.versions, bun: "1.4.4" }, execPath, PATH });
  t.after(() => set(saved));
}

// An OpenCode executable: a CLI that runs scripts with its own Bun when BUN_BE_BUN is set.
function fakeOpenCode(directory, embedded = true) {
  const file = path.join(directory, "opencode");
  const run = `[ "$BUN_BE_BUN" = 1 ] || exit 1\n[ "$1" = --revision ] && exit 0\nexec "${process.execPath}" "$@"`;
  fs.writeFileSync(file, `#!/bin/sh\n${embedded ? run : "exit 1"}\n`, { mode: 0o755 });
  return file;
}

test("returns a private ACP mcpServers entry for the relay", async () => {
  const { directory, server, close } = await opened([]);
  try {
    assert.match(server.name, /^agynative[a-z0-9]{12}$/);
    if (process.versions.bun) assert.equal(server.command, process.execPath);
    else assert.match(path.basename(server.command), /^node(?:\.exe)?$/i);
    assert.equal(server.args.length, 1);
    assert.ok(path.isAbsolute(server.args[0]), "relay path must be absolute");
    assert.equal(path.basename(server.args[0]), "relay.mjs");
    const endpoint = socketValue(server);
    const capability = capabilityValue(server);
    assert.ok(endpoint.length > 0);
    assert.match(capability, /^[0-9a-f]{64}$/);
    if (process.platform !== "win32") {
      assert.equal(path.dirname(endpoint), directory, "socket must live inside the session directory");
      assert.ok(fs.existsSync(endpoint), "socket must be listening before the entry is returned");
    }
  } finally {
    close();
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test("initialize echoes the protocol version and advertises tools", async () => {
  const tools = [{ name: "read", description: "read a file", inputSchema: { type: "object" } }];
  const { directory, server, close } = await opened(tools);
  const client = relayClient(server);
  try {
    const init = await client.call("initialize", { protocolVersion: "2025-11-25" });
    assert.equal(init.result.protocolVersion, "2025-11-25");
    assert.deepEqual(init.result.capabilities, { tools: {} });
    assert.equal(init.result.serverInfo.name, "opencode");
    const noVersion = await client.call("initialize", {});
    assert.equal(noVersion.result.protocolVersion, "2025-03-26");
    const pong = await client.call("ping", {});
    assert.deepEqual(pong.result, {});
  } finally {
    client.kill();
    close();
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test("the relay advertises OpenCode tools when an agy wrapper clears PATH", async (t) => {
  const tools = ["read", "grep"].map((name) => ({ name, inputSchema: { type: "object" } }));
  const { directory, server, close } = await opened(tools);
  t.after(() => {
    close();
    fs.rmSync(directory, { recursive: true, force: true });
  });
  assert.ok(path.isAbsolute(server.command), "resolve Node before entering the wrapper");
  const client = relayClient(server, { PATH: directory });
  try {
    await client.call("initialize", { protocolVersion: "2025-11-25" });
    assert.deepEqual((await client.call("tools/list", {})).result.tools, tools);
  } finally {
    client.kill();
  }
});

for (const [title, prepare] of [
  ["inside OpenCode the relay runs on its embedded Bun and needs no Node", (running) => fakeOpenCode(running)],
  // Homebrew deletes the running version when it upgrades OpenCode.
  ["after an upgrade the relay runs on the new OpenCode in PATH", (running, bin) => fakeOpenCode(bin)],
  ["the relay uses Node when no OpenCode executable can act as Bun", (running, bin) => {
    fakeOpenCode(bin, false);
    fs.symlinkSync(process.execPath, path.join(bin, "node"));
    return path.join(bin, "node");
  }],
]) {
  test(title, { skip: process.platform === "win32" }, async (t) => {
    const [running, bin] = [tmpdir(), tmpdir()];
    const expected = prepare(running, bin);
    const bun = path.basename(expected) === "opencode" ? [{ name: "BUN_BE_BUN", value: "1" }] : [];
    actAsOpenCode(t, path.join(running, "opencode"), bin);
    const tools = [{ name: "read", inputSchema: { type: "object" } }];
    const { directory, server, close } = await opened(tools);
    t.after(() => {
      close();
      for (const dir of [directory, running, bin]) fs.rmSync(dir, { recursive: true, force: true });
    });
    assert.equal(server.command, expected);
    assert.deepEqual(server.env.filter(({ name }) => name.startsWith("BUN")), bun);
    const client = relayClient(server, { PATH: directory });
    try {
      assert.deepEqual((await client.call("tools/list", {})).result.tools, tools);
    } finally {
      client.kill();
    }
  });
}

test("tools/list advertises exactly the given tools, schemas intact", async () => {
  const tools = [
    { name: "read", description: "read a file", inputSchema: { type: "object", properties: { path: { type: "string" } } } },
    { name: "write", description: "write a file", inputSchema: { type: "object" } },
  ];
  const { directory, server, close } = await opened(tools);
  const client = relayClient(server);
  try {
    const list = await client.call("tools/list", {});
    assert.deepEqual(list.result.tools, tools);
  } finally {
    client.kill();
    close();
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test("server/discover is answered method-not-found like the Go proxy", async () => {
  const { directory, server, close } = await opened([]);
  const client = relayClient(server);
  try {
    const discover = await client.call("server/discover", {});
    assert.equal(discover.error.code, -32601);
  } finally {
    client.kill();
    close();
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test("tools/call routes an advertised tool to onCall and returns its result", async () => {
  const seen = [];
  const { directory, server, close } = await opened(
    [{ name: "read", description: "read a file", inputSchema: { type: "object" } }],
    async ({ name, args, signal }) => {
      seen.push({ name, args, signal });
      return { content: [{ type: "text", text: `read ${args.path}` }] };
    },
  );
  const client = relayClient(server);
  try {
    const result = await client.call("tools/call", { name: "read", arguments: { path: "/tmp/a" } });
    assert.deepEqual(result.result.content, [{ type: "text", text: "read /tmp/a" }]);
    assert.equal(seen.length, 1);
    assert.equal(seen[0].name, "read");
    assert.deepEqual(seen[0].args, { path: "/tmp/a" });
    assert.ok(seen[0].signal instanceof AbortSignal);
  } finally {
    client.kill();
    close();
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test("rejects unknown tools and non-object arguments without calling onCall", async () => {
  let calls = 0;
  const { directory, server, close } = await opened(
    [{ name: "read", description: "read", inputSchema: { type: "object" } }],
    async () => {
      calls += 1;
      return { content: [] };
    },
  );
  const client = relayClient(server);
  try {
    const unknown = await client.call("tools/call", { name: "nope", arguments: {} });
    assert.equal(unknown.error.code, -32602);
    const badArgs = await client.call("tools/call", { name: "read", arguments: "not-an-object" });
    assert.equal(badArgs.error.code, -32602);
    assert.equal(calls, 0, "rejected calls must never reach onCall");
  } finally {
    client.kill();
    close();
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test("each session has its own socket and capability, and a mismatched capability is refused", async () => {
  const a = await opened([{ name: "alpha", description: "", inputSchema: { type: "object" } }]);
  const b = await opened([{ name: "beta", description: "", inputSchema: { type: "object" } }]);
  try {
    assert.notEqual(a.server.name, b.server.name);
    assert.notEqual(socketValue(a.server), socketValue(b.server));
    assert.notEqual(capabilityValue(a.server), capabilityValue(b.server));

    const child = spawn("node", a.server.args, {
      stdio: ["pipe", "pipe", "pipe"],
      env: {
        ...process.env,
        [SOCKET_ENV]: socketValue(a.server),
        [CAPABILITY_ENV]: capabilityValue(b.server),
      },
    });
    let out = "";
    child.stdout.on("data", (d) => {
      out += d;
    });
    child.stdin.write(JSON.stringify({ jsonrpc: "2.0", id: 1, method: "initialize", params: {} }) + "\n");
    const { code, signal } = await new Promise((resolve) => child.on("exit", (c, s) => resolve({ code: c, signal: s })));
    assert.ok(code !== null || signal !== null, "the mismatched relay must be closed");
    assert.equal(out, "", "a refused relay must answer nothing");
  } finally {
    a.close();
    b.close();
    fs.rmSync(a.directory, { recursive: true, force: true });
    fs.rmSync(b.directory, { recursive: true, force: true });
  }
});

test("notifications/cancelled aborts the in-flight call signal", async () => {
  const started = deferred();
  const aborted = deferred();
  let capturedSignal;
  const { directory, server, close } = await opened(
    [{ name: "long", description: "", inputSchema: { type: "object" } }],
    ({ signal }) => {
      capturedSignal = signal;
      started.resolve();
      return new Promise((resolve, reject) => {
        signal.addEventListener("abort", () => {
          aborted.resolve();
          reject(new Error("aborted"));
        }, { once: true });
      });
    },
  );
  const client = relayClient(server);
  try {
    const id = client.send("tools/call", { name: "long", arguments: {} });
    await started.promise;
    client.notify("notifications/cancelled", { requestId: id });
    await aborted.promise;
    assert.equal(capturedSignal.aborted, true);
    const reply = await client.wait(id);
    assert.equal(reply.error.code, -32800);
  } finally {
    client.kill();
    close();
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test("close() is idempotent, unlinks the socket, and aborts pending calls", async () => {
  const started = deferred();
  let aborted = false;
  const { directory, server, close } = await opened(
    [{ name: "slow", description: "", inputSchema: { type: "object" } }],
    ({ signal }) => {
      started.resolve();
      return new Promise((resolve, reject) => {
        signal.addEventListener("abort", () => {
          aborted = true;
          reject(new Error("aborted"));
        }, { once: true });
      });
    },
  );
  const client = relayClient(server);
  try {
    const id = client.send("tools/call", { name: "slow", arguments: {} });
    await started.promise;
    close();
    close();
    assert.equal(aborted, true, "close must abort the pending signal");
    if (process.platform !== "win32") {
      assert.equal(fs.existsSync(socketValue(server)), false, "close must unlink the socket");
    }
    await client.exited();
  } finally {
    close();
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

test("onDisconnect fires once when the relay goes away unexpectedly", async () => {
  const disconnected = deferred();
  let count = 0;
  const { directory, server, close } = await opened(
    [{ name: "read", description: "", inputSchema: { type: "object" } }],
    async () => ({ content: [] }),
    () => {
      count += 1;
      disconnected.resolve();
    },
  );
  const client = relayClient(server);
  try {
    await client.call("initialize", {}); // proves the relay connected and authenticated
    client.kill();
    await disconnected.promise;
    assert.equal(count, 1);
    close();
  } finally {
    client.kill();
    close();
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

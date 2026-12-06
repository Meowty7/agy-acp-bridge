"use strict";

const assert = require("node:assert/strict");
const crypto = require("node:crypto");
const fs = require("node:fs");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const { spawn } = require("node:child_process");
const { test } = require("node:test");

const launcher = path.join(__dirname, "..", "bin", "agy-acp-bridge.js");
const { assetName } = require(launcher);
const fakeBinary = "#!/bin/sh\necho \"fake bridge $*\"\nexit 7\n";

function serve(files) {
  const hits = [];
  const server = http.createServer((req, res) => {
    hits.push(req.url);
    const body = files[req.url];
    if (body === undefined) {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200).end(body);
  });
  return new Promise((resolve) => {
    server.listen(0, "127.0.0.1", () => resolve({ server, hits, base: `http://127.0.0.1:${server.address().port}` }));
  });
}

// Async on purpose: the fake release server runs in this process, so a synchronous
// spawn would block it from answering the launcher's downloads.
function run(base, cache, args) {
  return new Promise((resolve) => {
    const child = spawn(process.execPath, [launcher, ...args], {
      env: { ...process.env, AGY_ACP_BRIDGE_DOWNLOAD_BASE: base, AGY_ACP_BRIDGE_CACHE: cache, AGY_ACP_BRIDGE_BIN: "" },
    });
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (d) => (stdout += d));
    child.stderr.on("data", (d) => (stderr += d));
    child.on("close", (status) => resolve({ status, stdout, stderr }));
  });
}

test("asset names cover Linux, Windows, and macOS release builds", () => {
  assert.equal(assetName("linux", "x64"), "agy-acp-bridge-linux-amd64");
  assert.equal(assetName("linux", "arm64"), "agy-acp-bridge-linux-arm64");
  assert.equal(assetName("win32", "x64"), "agy-acp-bridge-windows-amd64.exe");
  assert.equal(assetName("win32", "arm64"), "agy-acp-bridge-windows-arm64.exe");
  assert.equal(assetName("darwin", "arm64"), "agy-acp-bridge-darwin-arm64");
  assert.equal(assetName("darwin", "x64"), "agy-acp-bridge-darwin-amd64");
  assert.throws(() => assetName("freebsd", "x64"), /not supported/);
  assert.throws(() => assetName("linux", "ia32"), /not supported/);
});

test("downloads once, verifies the checksum, caches, and forwards args and exit code", async () => {
  const asset = assetName(process.platform, process.arch);
  const sum = crypto.createHash("sha256").update(fakeBinary).digest("hex");
  const { server, hits, base } = await serve({
    [`/${asset}`]: fakeBinary,
    "/SHA256SUMS": `${sum}  ${asset}\n`,
  });
  const cache = fs.mkdtempSync(path.join(os.tmpdir(), "agy-launcher-"));
  try {
    const first = await run(base, cache, ["mcp-stdio", "--x"]);
    assert.equal(first.status, 7, first.stderr);
    assert.equal(first.stdout, "fake bridge mcp-stdio --x\n");
    const second = await run(base, cache, ["again"]);
    assert.equal(second.status, 7, second.stderr);
    assert.equal(second.stdout, "fake bridge again\n");
    assert.equal(hits.filter((h) => h === `/${asset}`).length, 1, "second run must use the cache");
  } finally {
    server.close();
    fs.rmSync(cache, { recursive: true, force: true });
  }
});

test("refuses a binary whose checksum does not match and caches nothing", async () => {
  const asset = assetName(process.platform, process.arch);
  const { server, base } = await serve({
    [`/${asset}`]: fakeBinary,
    "/SHA256SUMS": `${"0".repeat(64)}  ${asset}\n`,
  });
  const cache = fs.mkdtempSync(path.join(os.tmpdir(), "agy-launcher-"));
  try {
    const result = await run(base, cache, []);
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /checksum mismatch/);
    assert.deepEqual(fs.readdirSync(cache).filter((f) => !f.startsWith(".")), []);
  } finally {
    server.close();
    fs.rmSync(cache, { recursive: true, force: true });
  }
});

test("a bridge killed by a signal makes the launcher die by the same signal", { skip: process.platform === "win32" }, async () => {
  const killer = "#!/bin/sh\nkill -TERM $$\n";
  const asset = assetName(process.platform, process.arch);
  const sum = crypto.createHash("sha256").update(killer).digest("hex");
  const { server, base } = await serve({ [`/${asset}`]: killer, "/SHA256SUMS": `${sum}  ${asset}\n` });
  const cache = fs.mkdtempSync(path.join(os.tmpdir(), "agy-launcher-"));
  try {
    const child = spawn(process.execPath, [launcher], {
      env: { ...process.env, AGY_ACP_BRIDGE_DOWNLOAD_BASE: base, AGY_ACP_BRIDGE_CACHE: cache, AGY_ACP_BRIDGE_BIN: "" },
    });
    const [code, signal] = await new Promise((resolve) => child.on("exit", (c, s) => resolve([c, s])));
    assert.equal(signal, "SIGTERM", `exited with code ${code} instead`);
  } finally {
    server.close();
    fs.rmSync(cache, { recursive: true, force: true });
  }
});

test("a custom cache directory keeps one subdirectory per version", async () => {
  const asset = assetName(process.platform, process.arch);
  const sum = crypto.createHash("sha256").update(fakeBinary).digest("hex");
  const { server, base } = await serve({ [`/${asset}`]: fakeBinary, "/SHA256SUMS": `${sum}  ${asset}\n` });
  const cache = fs.mkdtempSync(path.join(os.tmpdir(), "agy-launcher-"));
  try {
    const result = await run(base, cache, ["x"]);
    assert.equal(result.status, 7, result.stderr);
    const { version } = require("../package.json");
    assert.ok(fs.existsSync(path.join(cache, version, asset)), "binary must sit under <cache>/<version>/");
  } finally {
    server.close();
    fs.rmSync(cache, { recursive: true, force: true });
  }
});

test("a bridge killed by SIGPIPE, which Node ignores, still makes the launcher fail", { skip: process.platform === "win32" }, async () => {
  const piped = "#!/bin/sh\nkill -PIPE $$\n";
  const asset = assetName(process.platform, process.arch);
  const sum = crypto.createHash("sha256").update(piped).digest("hex");
  const { server, base } = await serve({ [`/${asset}`]: piped, "/SHA256SUMS": `${sum}  ${asset}\n` });
  const cache = fs.mkdtempSync(path.join(os.tmpdir(), "agy-launcher-"));
  try {
    const child = spawn(process.execPath, [launcher], {
      env: { ...process.env, AGY_ACP_BRIDGE_DOWNLOAD_BASE: base, AGY_ACP_BRIDGE_CACHE: cache, AGY_ACP_BRIDGE_BIN: "" },
    });
    const [code, signal] = await new Promise((resolve) => child.on("exit", (c, s) => resolve([c, s])));
    assert.ok(signal === "SIGPIPE" || code === 128 + os.constants.signals.SIGPIPE, `code ${code}, signal ${signal}`);
  } finally {
    server.close();
    fs.rmSync(cache, { recursive: true, force: true });
  }
});

#!/usr/bin/env node
"use strict";

// Launcher for the agy-acp-bridge Go binary. On first run it downloads the release
// binary for this platform from GitHub, checks it against the release's SHA256SUMS,
// caches it, and from then on just executes it. No install scripts are used, so it
// works the same under npm, pnpm and Bun (which block postinstall by default).

const crypto = require("node:crypto");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { spawn } = require("node:child_process");

const { version } = require("../package.json");
const REPO = "Meowty7/agy-acp-bridge";

function assetName(platform, arch) {
  const goArch = { x64: "amd64", arm64: "arm64" }[arch];
  if (!goArch) throw new Error(`architecture ${arch} is not supported (x64 and arm64 are)`);
  if (platform === "linux") return `agy-acp-bridge-linux-${goArch}`;
  if (platform === "win32") return `agy-acp-bridge-windows-${goArch}.exe`;
  if (platform === "darwin") return `agy-acp-bridge-darwin-${goArch}`;
  throw new Error(`platform ${platform} is not supported (linux, win32 and darwin are)`);
}

function cacheDir() {
  // A custom cache is a root too: one subdirectory per version, so an upgrade never
  // runs the binary an older version left behind.
  if (process.env.AGY_ACP_BRIDGE_CACHE) return path.resolve(process.env.AGY_ACP_BRIDGE_CACHE, version);
  const base =
    process.env.XDG_CACHE_HOME ||
    (process.platform === "win32" && process.env.LOCALAPPDATA) ||
    path.join(os.homedir(), ".cache");
  return path.resolve(base, "agy-acp-bridge", version);
}

async function fetchBuffer(url) {
  const res = await fetch(url, { redirect: "follow" });
  if (!res.ok) throw new Error(`download failed: ${url} (HTTP ${res.status})`);
  return Buffer.from(await res.arrayBuffer());
}

async function ensureBinary() {
  if (process.env.AGY_ACP_BRIDGE_BIN) return process.env.AGY_ACP_BRIDGE_BIN;
  const asset = assetName(process.platform, process.arch);
  const dir = cacheDir();
  const target = path.resolve(dir, asset); // absolute, so spawn never searches PATH
  if (fs.existsSync(target)) return target;

  const base = process.env.AGY_ACP_BRIDGE_DOWNLOAD_BASE || `https://github.com/${REPO}/releases/download/v${version}`;
  const [sums, binary] = await Promise.all([fetchBuffer(`${base}/SHA256SUMS`), fetchBuffer(`${base}/${asset}`)]);
  const line = sums.toString("utf8").split("\n").find((l) => l.trim().endsWith(`  ${asset}`));
  if (!line) throw new Error(`SHA256SUMS has no entry for ${asset}`);
  const want = line.trim().split(/\s+/)[0];
  const got = crypto.createHash("sha256").update(binary).digest("hex");
  if (want !== got) throw new Error(`checksum mismatch for ${asset}: expected ${want}, got ${got}`);

  fs.mkdirSync(dir, { recursive: true });
  const tmp = path.join(dir, `.${asset}.${crypto.randomUUID()}.tmp`);
  try {
    fs.writeFileSync(tmp, binary, { mode: 0o755, flag: "wx" });
    try {
      fs.renameSync(tmp, target);
    } catch (err) {
      if (process.platform !== "win32" || !fs.existsSync(target)) throw err;
    }
  } finally {
    fs.rmSync(tmp, { force: true });
  }
  return target;
}

async function main() {
  const binary = await ensureBinary();
  const child = spawn(binary, process.argv.slice(2), { stdio: "inherit" });
  const sigs = process.platform === "win32" ? ["SIGINT", "SIGTERM"] : ["SIGINT", "SIGTERM", "SIGHUP"];
  const forward = (sig) => child.kill(sig);
  for (const sig of sigs) process.on(sig, forward);
  child.on("error", (err) => {
    console.error(`agy-acp-bridge: ${err.message}`);
    process.exit(1);
  });
  child.on("exit", (code, signal) => {
    if (signal) {
      // Without the forwarders the signal takes its default action and ends this process.
      for (const sig of sigs) process.removeListener(sig, forward);
      // Node ignores some signals (SIGPIPE), so fail with the shell's 128 + n if it survives.
      process.exitCode = 128 + (os.constants.signals[signal] ?? 0);
      process.kill(process.pid, signal);
    } else process.exit(code ?? 1);
  });
}

if (require.main === module) {
  main().catch((err) => {
    console.error(`agy-acp-bridge: ${err.message}`);
    process.exit(1);
  });
}

module.exports = { assetName, ensureBinary };

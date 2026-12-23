import { createHash } from "node:crypto";
import { closeSync, constants, fstatSync, ftruncateSync, openSync, writeSync } from "node:fs";
import { dirname, join } from "node:path";

function numberedRead(input, text) {
  const path = input?.path ?? input?.filePath;
  if (typeof path !== "string" || !path || typeof text !== "string") return;
  const offset = input.offset ?? 1;
  if (!Number.isSafeInteger(offset) || offset < 1) return;
  const lines = text.split("\n");
  const header = /^Read file .+, lines (\d+)-(\d+)$/.exec(lines[0]);
  if (header) lines.shift();
  let count = 0;
  while (count < lines.length && lines[count].startsWith(`${offset + count}: `)) count++;
  if (!count || !Number.isSafeInteger(offset + count) || lines.slice(count).some((line) => /^\d+: /.test(line))) return;
  if (header && (Number(header[1]) !== offset || Number(header[2]) !== offset + count - 1)) return;
  return { path, offset, lines, count, header: header?.[0] };
}

function fold({ offset, lines, count, header }, matches, metrics) {
  const out = header ? [header] : [];
  for (let i = 0; i < count;) {
    if (!matches[i]) {
      out.push(lines[i++]);
      continue;
    }
    const start = i;
    while (i < count && matches[i]) i++;
    const original = lines.slice(start, i).join("\n");
    const marker = `[lines ${offset + start}-${offset + i - 1} unchanged from earlier read]`;
    const saved = Buffer.byteLength(original) - Buffer.byteLength(marker);
    metrics.repeatedLines += i - start;
    metrics.savedBytes += Math.max(0, saved);
    if (saved <= 0) matches.fill(false, start, i);
    out.push(saved > 0 ? marker : original);
  }
  return out.concat(lines.slice(count)).join("\n");
}

export function compactRead(files, input, text, metrics) {
  const read = numberedRead(input, text);
  if (!read) return text;
  const previous = files.get(read.path) ?? new Map();
  files.set(read.path, previous);
  const matches = [];
  for (let i = 0; i < read.count; i++) {
    matches.push(previous.get(read.offset + i) === read.lines[i]);
    previous.set(read.offset + i, read.lines[i]);
  }
  return fold(read, matches, metrics);
}

const hash = (value) => createHash("sha256").update(value, "utf16le").digest("hex");
const maxLines = 8192;
const maxAge = 5 * 60 * 1000;

// Background services may discard stderr. Keep only aggregate counts in the native cache.
export function recordReadMetrics(cwd, line) {
  try {
    const file = join(dirname(cwd), "read-metrics.log");
    const flags = constants.O_WRONLY | constants.O_APPEND | constants.O_CREAT | constants.O_NOFOLLOW | constants.O_NONBLOCK;
    const fd = openSync(file, flags, 0o600);
    try {
      const stat = fstatSync(fd);
      if (!stat.isFile() || stat.nlink !== 1) return;
      if (stat.size + line.length + 1 > 1048576) ftruncateSync(fd);
      writeSync(fd, line + "\n");
    } finally {
      closeSync(fd);
    }
  } catch {
    // A cache failure must never interrupt a completed turn.
  }
}

// A live index lasts at most one primary prompt. Only fingerprints survive a call.
export class LiveReads {
  index = new Map();
  sequence = 0;
  liveReads = 0;
  liveBytes = 0;
  wouldSaveBytes = 0;
  liveSavedBytes = 0;

  constructor(mode) {
    this.mode = mode;
  }

  reset() {
    this.index.clear();
  }

  apply(call, result, known = this.sequence, now = performance.now()) {
    if (call.toolName !== "read") return result;
    const [block] = result.content;
    if (result.isError || result.content.length !== 1 || block.type !== "text" || typeof block.text !== "string") {
      this.reset();
      return result;
    }
    const bytes = Buffer.byteLength(block.text);
    const read = bytes <= 65536 && numberedRead(JSON.parse(call.input), block.text);
    if (!read || read.count > maxLines) {
      this.reset();
      return result;
    }
    this.liveReads++;
    this.liveBytes += bytes;
    const sequence = ++this.sequence;
    const path = hash(read.path);
    if (this.index.size + read.count > maxLines) {
      let size = this.index.size;
      for (let i = 0; i < read.count; i++) {
        if (!this.index.has(`${path}:${read.offset + i}`)) size++;
      }
      if (size > maxLines) this.reset();
    }
    const matches = [];
    const changes = [];
    const entries = [];
    let restore = false;
    for (let i = 0; i < read.count; i++) {
      const key = `${path}:${read.offset + i}`;
      const previous = this.index.get(key);
      const entry = { hash: hash(read.lines[i]), sequence, at: now, hidden: false };
      // A queued call cannot refer to an answer that was still pending when it was issued.
      const recent = previous && previous.sequence <= known && now - previous.at <= maxAge;
      const same = recent && previous.hash === entry.hash;
      if (recent && !same) changes.push(i);
      if (recent && previous.hidden) restore = true;
      matches.push(same);
      entries.push(entry);
      this.index.set(key, entry);
    }
    if (restore) return result;
    for (const i of changes) matches.fill(false, Math.max(0, i - 1), i + 2);
    const metrics = { repeatedLines: 0, savedBytes: 0 };
    const text = fold(read, matches, metrics);
    if (!metrics.savedBytes) return result;
    // Simulate the same full reread fallback in observe mode.
    for (let i = 0; i < read.count; i++) entries[i].hidden = Boolean(matches[i]);
    this.wouldSaveBytes += metrics.savedBytes;
    if (this.mode !== "adaptive") return result;
    this.liveSavedBytes += metrics.savedBytes;
    return { ...result, content: [{ ...block, text }] };
  }

  takeMetrics() {
    const metrics = ` dedup=${this.mode} liveReads=${this.liveReads} liveBytes=${this.liveBytes}` +
      ` wouldSaveBytes=${this.wouldSaveBytes} liveSavedBytes=${this.liveSavedBytes}`;
    this.liveReads = this.liveBytes = this.wouldSaveBytes = this.liveSavedBytes = 0;
    return metrics;
  }
}

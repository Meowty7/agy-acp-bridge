import { createHash } from "node:crypto";
import { isDeepStrictEqual } from "node:util";
import { BridgeError } from "./acp.mjs";
import { compactRead } from "./reads.mjs";

// Match the wire representation before Buffer.toJSON or per-byte enumeration.
function historyPart(_, part) {
  if (part?.data instanceof Uint8Array && ["file", "image-data", "file-data"].includes(part.type)) {
    const { buffer, byteOffset, byteLength } = part.data;
    return { ...part, data: Buffer.from(buffer, byteOffset, byteLength).toString("base64") };
  }
  return part;
}

export function digest(value, replacer = historyPart) {
  return createHash("sha256").update(JSON.stringify(value, replacer)).digest("hex");
}

function sortedKeys(_, value) {
  if (!value || typeof value !== "object" || Array.isArray(value)) return value;
  return Object.fromEntries(Object.keys(value).sort().map((key) => [key, value[key]]));
}

function image({ mediaType, data }) {
  if (!mediaType?.startsWith("image/") || data instanceof URL) throw new BridgeError(400, "Unsupported attachment");
  return { type: "image", mimeType: mediaType, data: typeof data === "string" ? data : Buffer.from(data).toString("base64") };
}

function outputBlocks(output) {
  if (output.type === "content") {
    return output.value.map((part) => {
      if (part.type === "text") return { type: "text", text: part.text };
      if (part.type === "image-data" || part.type === "file-data") return image(part);
      throw new BridgeError(400, "Unsupported tool output");
    });
  }
  const value = output.type === "execution-denied" ? output.reason ?? "Tool execution denied" : output.value;
  return [{ type: "text", text: typeof value === "string" ? value : JSON.stringify(value) }];
}

// The last tool result with its media, and what arrived while the tool ran: messages, background
// results and system updates. OpenCode sends everything after the result as user messages.
export function lastResult(messages) {
  const index = messages.findLastIndex((m) => m.role !== "user");
  if (messages[index]?.role !== "tool") return;
  const content = messages[index + 1]?.content ?? [];
  const media = content[0]?.text === "Attached media from tool result:" && content[1]?.type === "file";
  const end = index + (media ? 2 : 1);
  return { index, result: messages.slice(index, end), arrived: messages.slice(end) };
}

function parsedInput(input) {
  if (typeof input !== "string") return input;
  try { return JSON.parse(input); } catch { return; }
}

export function toolResult(messages, { index, result: [result, media] }, call, previous) {
  const assistant = messages[index - 1];
  const part = result.content[0];
  const calls = assistant?.content.filter((p) => p.type === "tool-call") ?? [];
  if (index !== previous.length + 1 || digest(messages.slice(0, previous.length)) !== previous.history ||
      result.content.length !== 1 || part?.type !== "tool-result" ||
      part.toolCallId !== call.toolCallId || part.toolName !== call.toolName ||
      assistant?.role !== "assistant" || calls.length !== 1 || calls[0].toolCallId !== call.toolCallId ||
      calls[0].toolName !== call.toolName || (calls[0].input !== call.input &&
        !isDeepStrictEqual(parsedInput(calls[0].input), JSON.parse(call.input)))) {
    throw new BridgeError(409, "Unmatched tool result");
  }
  const content = outputBlocks(part.output);
  if (media) content.push(...media.content.slice(1).map(image));
  return { content, isError: /^(error-|execution-denied)/.test(part.output.type) };
}

// At an agent's step limit OpenCode ends the request with this note, but never adds it to the history.
// A reply cut by a restart can also come last, so check the text. The first form is from OpenCode 2.5.
const lastStepNote = /^(?:CRITICAL - MAXIMUM STEPS REACHED|This is your last step: (?:only (\S+) will run)?)/;

function takeLastStep(messages) {
  const { role, content } = messages.at(-1) ?? {};
  const text = role === "assistant" && content.length === 1 && content[0].text;
  const note = text && lastStepNote.exec(text);
  if (!note) return;
  messages.pop();
  // agy does keep it, so say when it stops applying.
  return { text: `${text} Tools will work again after the next user message.`, tool: note[1] };
}

export function request(modelId, options, config = {}) {
  const headers = new Headers(options.headers);
  const effort = headers.get("x-agy-effort");
  if (/^(low|medium|high|xhigh)$/.test(effort)) {
    modelId = modelId.replace(/-(low|medium|high|xhigh)$/, `-${effort}`);
  }
  const kind = headers.get("x-agy-request-kind") ?? "primary";
  if (kind === "compaction" && config.nativeCompactionModel) modelId = config.nativeCompactionModel;
  const sessionID = headers.get("x-agy-session-id") || headers.get("x-opencode-session-id");
  const key = kind === "primary" && sessionID;
  const system = options.prompt.filter((m) => m.role === "system").map((m) => m.content).join("\n\n");
  const messages = options.prompt.filter((m) => m.role !== "system");
  const lastStep = key ? takeLastStep(messages) : undefined;
  const last = key ? lastResult(messages) : undefined;
  const choice = options.toolChoice;
  const tools = !key || choice?.type === "none" ? [] : (options.tools ?? [])
    .filter((t) => t.type === "function" && (choice?.type !== "tool" || t.name === choice.toolName))
    .map(({ name, description = "", inputSchema }) => ({ name, description, inputSchema }));
  let readRules = "";
  if (config.nativeCompactReads === true && tools.some((t) => t.name === "read")) {
    readRules += "\n\nUse targeted reads. Avoid overlapping ranges already in context unless the file may have changed or verification is needed.";
    if (tools.some((t) => t.name === "grep")) {
      readRules += " Use grep to locate relevant lines first. Its regex syntax excludes look-around and backreferences.";
    }
  }
  if (config.nativeReadDedup === "adaptive" && tools.some((t) => t.name === "read")) {
    readRules += "\n\nA read may reference unchanged lines shown earlier. If you need the full text, request the same range again.";
  }
  // Discovery order can change between turns. Keep the original order on the wire.
  const catalog = [...tools].sort((a, b) => a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
  return { modelId, kind, key, sessionID, system, readRules, messages, last, lastStep, tools,
    config: digest([modelId, catalog], sortedKeys) };
}

// The lines that changed between two system prompts, from the first difference to the last.
export function systemChange(before, after) {
  const old = before.split("\n");
  const now = after.split("\n");
  const shared = Math.min(old.length, now.length);
  let start = 0;
  while (start < shared && old[start] === now[start]) start++;
  let end = 0;
  while (end < shared - start && old.at(-1 - end) === now.at(-1 - end)) end++;
  const [removed, added] = [old, now].map((lines) => lines.slice(start, lines.length - end).join("\n").trim());
  return { removed, added };
}

export function systemUpdate({ removed, added }) {
  return "Your system instructions changed. Everything else in them still applies." +
    (removed && `\n\nThese lines no longer apply:\n${removed}`) +
    (added && `\n\nThese lines are new. Follow them from now on:\n${added}`);
}

// Ignore provider metadata and hidden reasoning when comparing the persisted assistant reply.
export function continuation({ length, history, answer, summary }, messages) {
  const reply = messages[length];
  const known = () => digest(messages.slice(0, length)) === history;
  // OpenCode asks again for a summary it could not use, without including that reply.
  if (summary && reply?.role === "user") return known() ? messages.slice(length) : undefined;
  if (reply?.role !== "assistant" || messages[length + 1]?.role !== "user") return;
  const text = reply.content.filter((p) => p.type === "text").map((p) => p.text).join("");
  return digest(text.trim()) === answer && known() ? messages.slice(length + 1) : undefined;
}

function readInput(assistant, result) {
  if (assistant?.role !== "assistant" || result.toolName !== "read" || !result.toolCallId ||
      !["text", "content"].includes(result.output.type)) return;
  const calls = assistant.content.filter((p) => p.type === "tool-call" && p.toolCallId === result.toolCallId);
  if (calls.length !== 1 || calls[0].toolName !== "read") return;
  return parsedInput(calls[0].input);
}

// agy silently drops text after ~192 KB per turn. Prime with complete UTF-8 chunks.
export function prompts(messages, readMetrics) {
  const files = readMetrics && new Map();
  const turns = [];
  let blocks = [];
  let bytes = 0;
  function append(text) {
    let data = Buffer.from(text);
    while (data.length) {
      let size = Math.min(180000 - bytes, data.length);
      while (size && (data[size] & 0xc0) === 0x80) size--;
      if (size) blocks.push({ type: "text", text: data.toString("utf8", 0, size) });
      bytes += size;
      data = data.subarray(size);
      if (data.length) {
        blocks.push({ type: "text", text: "\nContext still loading. Do not use tools. Reply only OK." });
        turns.push(blocks);
        blocks = [{ type: "text", text: "Continuation of the previous context:\n" }];
        bytes = 40;
      }
    }
  }
  for (const [index, { role, content }] of messages.entries()) {
    if (messages.length > 1) append(`\n\n${role}:\n`);
    for (const part of content) {
      if (part.type === "text") append(part.text);
      if (part.type === "file") blocks.push(image(part));
      if (part.type === "tool-call") {
        const args = typeof part.input === "string" ? part.input : JSON.stringify(part.input);
        append(`\n${part.toolName}(${args})`);
      }
      if (part.type === "tool-result") {
        append(`${part.toolName}:\n`);
        const result = outputBlocks(part.output);
        if (files && role === "tool" && result.length === 1 && result[0].type === "text") {
          const input = readInput(messages[index - 1], part);
          result[0].text = compactRead(files, input, result[0].text, readMetrics);
        }
        for (const block of result) {
          if (block.type === "text") append(block.text);
          else blocks.push(block);
        }
      }
    }
  }
  if (!blocks.length) throw new BridgeError(400, "Empty prompt");
  turns.push(blocks);
  return turns;
}

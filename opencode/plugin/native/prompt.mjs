import { createHash } from "node:crypto";
import { isDeepStrictEqual } from "node:util";
import { BridgeError } from "./acp.mjs";

export function digest(value, replacer) {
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
  const value = output.value ?? output.reason ?? "Tool execution denied";
  return [{ type: "text", text: typeof value === "string" ? value : JSON.stringify(value) }];
}

export function resultIndex(messages) {
  const last = messages.at(-1);
  const media = last?.role === "user" && last.content[0]?.text === "Attached media from tool result:" &&
    last.content[1]?.type === "file";
  const index = messages.length - (media ? 2 : 1);
  return messages[index]?.role === "tool" ? index : -1;
}

export function toolResult(messages, index, call, previous) {
  const result = messages[index];
  const assistant = messages[index - 1];
  const part = result?.content[0];
  const calls = assistant?.content.filter((p) => p.type === "tool-call") ?? [];
  if (index !== previous.length + 1 || digest(messages.slice(0, previous.length)) !== previous.history ||
      result.content.length !== 1 || part?.type !== "tool-result" ||
      part.toolCallId !== call.toolCallId || part.toolName !== call.toolName ||
      assistant?.role !== "assistant" || calls.length !== 1 || calls[0].toolCallId !== call.toolCallId ||
      calls[0].toolName !== call.toolName || (calls[0].input !== call.input &&
        !isDeepStrictEqual(calls[0].input, JSON.parse(call.input)))) {
    throw new BridgeError(409, "Unmatched tool result");
  }
  const content = outputBlocks(part.output);
  if (index < messages.length - 1) content.push(...messages.at(-1).content.slice(1).map(image));
  return { content, isError: /^(error-|execution-denied)/.test(part.output.type) };
}

export function request(modelId, options) {
  const headers = new Headers(options.headers);
  const effort = headers.get("x-agy-effort");
  if (/^(low|medium|high|xhigh)$/.test(effort)) {
    modelId = modelId.replace(/-(low|medium|high|xhigh)$/, `-${effort}`);
  }
  const kind = headers.get("x-agy-request-kind") ?? "primary";
  const key = kind === "primary" && (headers.get("x-agy-session-id") || headers.get("x-opencode-session-id"));
  const system = options.prompt.filter((m) => m.role === "system").map((m) => m.content).join("\n\n");
  const messages = options.prompt.filter((m) => m.role !== "system");
  const choice = options.toolChoice;
  const tools = !key || choice?.type === "none" ? [] : (options.tools ?? [])
    .filter((t) => t.type === "function" && (choice?.type !== "tool" || t.name === choice.toolName))
    .map(({ name, description = "", inputSchema }) => ({ name, description, inputSchema }));
  // Discovery order can change between turns. Keep the original order on the wire.
  const catalog = [...tools].sort((a, b) => a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
  return { modelId, key, system, messages, tools, config: digest([modelId, system, catalog], sortedKeys) };
}

// Ignore provider metadata and hidden reasoning when comparing the persisted assistant reply.
export function continuation(previous, messages) {
  const { length, history, answer } = previous;
  const reply = messages[length];
  if (reply?.role !== "assistant" || messages[length + 1]?.role !== "user") return;
  const text = reply.content.filter((p) => p.type === "text").map((p) => p.text).join("");
  if (digest(text.trim()) !== answer || digest(messages.slice(0, length)) !== history) return;
  return messages.slice(length + 1);
}

// agy silently drops text after ~192 KB per turn. Prime with complete UTF-8 chunks.
export function prompts(messages) {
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
  for (const { role, content } of messages) {
    if (messages.length > 1) append(`\n\n${role}:\n`);
    for (const part of content) {
      if (part.type === "text") append(part.text);
      if (part.type === "file") blocks.push(image(part));
      if (part.type === "tool-call") append(`\n${part.toolName}(${JSON.stringify(part.input)})`);
      if (part.type === "tool-result") {
        append(`${part.toolName}:\n`);
        for (const block of outputBlocks(part.output)) {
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

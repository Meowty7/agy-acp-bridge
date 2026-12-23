"use strict";

const assert = require("node:assert/strict");
const crypto = require("node:crypto");
const path = require("node:path");
const { register, registerHooks } = require("node:module");
const { test } = require("node:test");
const { pathToFileURL } = require("node:url");

const fakePluginURL = pathToFileURL(path.join(__dirname, "fakes", "opencode-plugin.mjs")).href;
if (process.versions.bun) {
  // Bun ignores Node's module hooks.
  require("bun:test").mock.module("@opencode/plugin", () => require("./fakes/opencode-plugin.mjs"));
} else if (typeof registerHooks === "function") {
  registerHooks({
    resolve(specifier, context, nextResolve) {
      if (specifier === "@opencode/plugin") return { url: fakePluginURL, shortCircuit: true };
      return nextResolve(specifier, context);
    },
  });
} else {
  register("./fakes/loader.mjs", pathToFileURL(__filename).href);
}

let pluginPromise;
function loadPlugin() {
  pluginPromise ??= import("../plugin/index.mjs");
  return pluginPromise;
}

function fakeCtx({ options = {}, providers = [], listError } = {}) {
  const hooks = [];
  const adds = [];
  let listCalls = 0;
  let transformCalls = 0;
  let current;
  const ctx = {
    options,
    provider: {
      list: async () => {
        listCalls += 1;
        if (listError) throw listError;
        return { data: providers };
      },
      transform: async (fn) => {
        transformCalls += 1;
        fn({
          get: (id) => (current && current.info.id === id ? current : undefined),
          add: (record) => {
            adds.push(record);
            current = record;
          },
          remove: (id) => {
            if (current?.info.id === id) current = undefined;
          },
        });
      },
    },
    session: {
      hook: (name, handler, opts) => {
        hooks.push({ name, handler, opts });
      },
    },
  };
  return { ctx, hooks, adds, listCalls: () => listCalls, transformCalls: () => transformCalls };
}

// Answers the plugin's bridge probe and health challenge for `token`, so the
// managed path can run against this fake instead of a real bridge.
function fakeBridgeFetch(token) {
  return async (url, init) => {
    if (String(url).endsWith("/v1/chat/completions")) {
      assert.equal(init.method, "POST");
      return { status: 401, json: async () => ({ error: { message: "missing or wrong bearer token" } }) };
    }
    if (String(url).endsWith("/health")) {
      const challenge = init.headers["X-Agy-Bridge-Challenge"];
      const proof = crypto.createHmac("sha256", token).update(`agy-acp-bridge/health/v1:${challenge}`).digest("hex");
      return { ok: true, status: 200, json: async () => ({ proof }) };
    }
    throw new Error(`unexpected fetch in test: ${url}`);
  };
}

test("a bare plugin entry defaults to native ACP without HTTP discovery", async () => {
  const fake = fakeCtx({ providers: [{ id: "antigravity" }] });
  const hooks = [];
  fake.ctx.aisdk = { hook: (name) => hooks.push(name) };
  const { cleanup, fetchCalls } = await runSetup(fake);
  assert.equal(fake.listCalls(), 0);
  assert.deepEqual(fetchCalls, []);
  assert.equal(fake.adds[0].info.id, "antigravity-native");
  assert.deepEqual(hooks, ["sdk"]);
  await cleanup();
});

test("explicit HTTP and legacy HTTP options retain the antigravity provider", async () => {
  for (const options of [{ native: false }, { port: 8799 }, { tokenFile: "unused" }, { turnHandling: true },
    { hooksOnly: true }, { turnHandling: false }]) {
    const fake = fakeCtx({ options, providers: [{ id: "antigravity" }] });
    const { fetchCalls } = await runSetup(fake);
    assert.equal(fake.listCalls(), options.hooksOnly ? 0 : 1);
    assert.equal(fake.transformCalls(), 0);
    assert.equal(fake.hooks.length, options.turnHandling ? 2 : 0);
    assert.deepEqual(fetchCalls, []);
  }
});

test("native rejects malformed transport options before starting a bridge", async () => {
  for (const native of [null, "false", 1]) {
    const fake = fakeCtx({ options: { native }, providers: [{ id: "antigravity" }] });
    await assert.rejects(runSetup(fake), /native must be a boolean/);
    assert.equal(fake.listCalls(), 0);
  }
});

test("explicit native mode overrides legacy HTTP options without probing HTTP", async () => {
  const fake = fakeCtx({ options: { native: true, port: 8799, turnHandling: true } });
  const sdkHooks = [];
  fake.ctx.aisdk = { hook: (name, handler, opts) => sdkHooks.push({ name, handler, opts }) };
  const { cleanup, fetchCalls } = await runSetup(fake);
  assert.equal(fetchCalls.length, 0);
  const added = fake.adds[0];
  assert.equal(added.info.id, "antigravity-native");
  assert.match(added.info.package, /^aisdk:/);
  assert.ok(added.models.some((m) => m.id === "gemini-4-neon"));
  const hook = sdkHooks.find((h) => h.name === "sdk");
  assert.equal(hook.opts.providerID, added.info.id);
  const event = { package: added.info.package.slice(6) };
  await hook.handler(event);
  assert.equal(event.sdk.languageModel("gemini-4-neon-low").specificationVersion, "v3");
  const req = { kind: "compaction", sessionID: "example", model: { variant: "high" },
    headers: { "x-opencode-session-id": "example" } };
  await fake.hooks.find((h) => h.name === "model.request" && h.opts.providerID === added.info.id).handler(req);
  assert.equal(req.headers["X-Agy-Request-Kind"], "compaction");
  assert.equal(req.headers["X-Agy-Effort"], "high");
  assert.equal(new Headers(req.headers).get("x-opencode-session-id"), "example");
  await cleanup();
});

test("the catalog offers Gemini Helium with its four efforts", async () => {
  const fake = fakeCtx({ options: { native: true } });
  fake.ctx.aisdk = { hook() {} };
  const { cleanup } = await runSetup(fake);
  const helium = fake.adds[0].models.find((m) => m.id === "gemini-helium");
  assert.equal(helium.name, "Gemini Helium");
  assert.equal(helium.modelID, "gemini-helium-medium");
  assert.deepEqual(helium.variants.map((v) => v.id), ["low", "medium", "high", "xhigh"]);
  assert.deepEqual(helium.limit, { context: 1000000, output: 65536 });
  await cleanup();
});

test("a deleted session is forgotten; other endings only interrupt its pending tool", async () => {
  const fake = fakeCtx({ options: { native: true } });
  let provide;
  fake.ctx.aisdk = { hook: (name, handler) => { if (name === "sdk") provide = handler; } };
  let start;
  const ready = new Promise((resolve) => { start = resolve; });
  fake.ctx.event = { async *subscribe({ types }) {
    await ready;
    yield* [
      { type: "session.execution.interrupted", created: 5, data: { sessionID: "a" } },
      { type: "session.execution.failed", created: 6, data: { sessionID: "b" } },
      { type: "session.deleted", created: 7, data: { sessionID: "c" } },
    ].filter((event) => types.includes(event.type));
  } };
  const { cleanup } = await runSetup(fake);
  const event = { package: fake.adds[0].info.package.slice(6) };
  await provide(event);
  const calls = [];
  for (const name of ["interrupt", "forget"]) event.sdk[name] = (...args) => calls.push([name, ...args]);
  start();
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.deepEqual(calls, [["interrupt", "a", 5], ["interrupt", "b", 6], ["forget", "c"]]);
  await cleanup();
});

test("live read dedup rejects unknown modes before creating the native SDK", async () => {
  for (const nativeReadDedup of [true, null, "auto", "adaptive "]) {
    const fake = fakeCtx({ options: { native: true, nativeReadDedup } });
    fake.ctx.aisdk = { hook() {} };
    await assert.rejects(runSetup(fake), /nativeReadDedup/);
  }
});

test("native compaction accepts only catalog ACP model IDs", async () => {
  for (const nativeCompactionModel of ["gemini-4-hydrogen-low", "gemini-helium-low", "unknown", "gemini-4-neon", null]) {
    const fake = fakeCtx({ options: { native: true, nativeCompactionModel } });
    fake.ctx.aisdk = { hook() {} };
    if (nativeCompactionModel?.endsWith("-low")) {
      const { cleanup } = await runSetup(fake);
      await cleanup();
    } else await assert.rejects(runSetup(fake), /nativeCompactionModel/);
  }
});

test("native idle timeout accepts only whole minutes from 1 through 60", async () => {
  for (const nativeIdleMinutes of [0, -1, 1.5, 61, "30", null]) {
    const fake = fakeCtx({ options: { native: true, nativeIdleMinutes } });
    fake.ctx.aisdk = { hook() {} };
    await assert.rejects(runSetup(fake), /nativeIdleMinutes/);
  }
});

test("a native plugin reload cannot reuse a disposed SDK from OpenCode's location cache", async (t) => {
  const cache = new Map();
  async function load() {
    const fake = fakeCtx({ options: { native: true } });
    let hook;
    fake.ctx.aisdk = { hook: (name, handler) => { if (name === "sdk") hook = handler; } };
    const { cleanup } = await runSetup(fake);
    const { id, package: pkg, settings, headers, body } = fake.adds[0].info;
    // OpenCode 2.5.1 checks this cache before running the SDK hook.
    const key = JSON.stringify({ id, pkg, settings, headers, body });
    if (!cache.has(key)) {
      const event = { package: pkg.slice(6) };
      await hook(event);
      cache.set(key, event.sdk);
    }
    return { sdk: cache.get(key), cleanup };
  }
  const first = await load();
  await first.cleanup();
  const second = await load();
  t.after(second.cleanup);
  assert.notEqual(second.sdk, first.sdk);
});

// Runs setup with fetch and the bridge launcher stubbed out: a manual provider
// must return before any of that, and the managed case answers the bridge
// probe from this process instead of a real bridge.
async function runSetup(fake, { fetchImpl, envToken } = {}) {
  const originalFetch = globalThis.fetch;
  const originalToken = process.env.AGY_PROXY_TOKEN;
  const originalBin = process.env.AGY_ACP_BRIDGE_BIN;
  const fetchCalls = [];
  globalThis.fetch = async (url, init) => {
    fetchCalls.push(String(url));
    if (!fetchImpl) throw new Error("unexpected fetch in test");
    return fetchImpl(url, init);
  };
  process.env.AGY_ACP_BRIDGE_BIN = path.join(__dirname, "fakes", "nonexistent-binary");
  if (envToken === undefined) delete process.env.AGY_PROXY_TOKEN;
  else process.env.AGY_PROXY_TOKEN = envToken;
  try {
    const plugin = (await loadPlugin()).default;
    const cleanup = await plugin.setup(fake.ctx);
    return { cleanup, fetchCalls };
  } finally {
    globalThis.fetch = originalFetch;
    if (originalToken === undefined) delete process.env.AGY_PROXY_TOKEN;
    else process.env.AGY_PROXY_TOKEN = originalToken;
    if (originalBin === undefined) delete process.env.AGY_ACP_BRIDGE_BIN;
    else process.env.AGY_ACP_BRIDGE_BIN = originalBin;
  }
}

test("registers scoped hooks for a manually configured provider without replacing it", async () => {
  const fake = fakeCtx({
    options: { providerID: "custom-agy", turnHandling: true, port: 8799 },
    providers: [{ id: "custom-agy" }],
  });

  const { cleanup, fetchCalls } = await runSetup(fake);

  assert.deepEqual(fake.hooks.map((hook) => hook.name), ["model.request", "retry"]);
  for (const hook of fake.hooks) assert.deepEqual(hook.opts, { providerID: "custom-agy" });
  assert.equal(fake.transformCalls(), 0, "manual provider config must not be replaced");
  assert.equal(fake.adds.length, 0);
  assert.deepEqual(fetchCalls, [], "manual provider must not probe or start a bridge");
  assert.equal(cleanup, undefined);
});

test("scopes hooks to the default provider when providerID is not set", async () => {
  const fake = fakeCtx({
    options: { turnHandling: true, port: 8799 },
    providers: [{ id: "antigravity" }],
  });

  await runSetup(fake);

  assert.deepEqual(fake.hooks.map((hook) => hook.name), ["model.request", "retry"]);
  for (const hook of fake.hooks) assert.deepEqual(hook.opts, { providerID: "antigravity" });
  assert.equal(fake.transformCalls(), 0);
});

test("registers no hooks unless turnHandling is exactly true", async () => {
  for (const turnHandling of [undefined, false, "true", 1]) {
    const fake = fakeCtx({
      options: { turnHandling, port: 8799 },
      providers: [{ id: "antigravity" }],
    });

    const { fetchCalls } = await runSetup(fake);

    assert.deepEqual(fake.hooks, [], `turnHandling=${String(turnHandling)} must stay legacy`);
    assert.equal(fake.transformCalls(), 0);
    assert.deepEqual(fetchCalls, []);
  }
});

test("hooksOnly returns after registering hooks, even when no provider is listed at setup", async () => {
  const token = "fake-token-for-tests";
  const fake = fakeCtx({
    options: { providerID: "custom-manual", turnHandling: true, hooksOnly: true, port: 8799 },
    providers: [],
  });

  const { cleanup, fetchCalls } = await runSetup(fake, { fetchImpl: fakeBridgeFetch(token), envToken: token });

  assert.deepEqual(fake.hooks.map((hook) => hook.name), ["model.request", "retry"]);
  for (const hook of fake.hooks) assert.deepEqual(hook.opts, { providerID: "custom-manual" });
  assert.equal(fake.listCalls(), 0, "hooksOnly must not call provider.list");
  assert.equal(fake.transformCalls(), 0);
  assert.equal(fake.adds.length, 0);
  assert.deepEqual(fetchCalls, [], "hooksOnly must not probe a bridge");
  assert.equal(cleanup, undefined);
});

test("hooksOnly does not call provider APIs or read tokens even when provider.list throws", async () => {
  const fake = fakeCtx({
    options: {
      providerID: "custom-manual",
      turnHandling: true,
      hooksOnly: true,
      // A directory: reading it as a token file would throw.
      tokenFile: __dirname,
    },
    providers: [],
    listError: new Error("provider list unavailable in test"),
  });

  const { cleanup, fetchCalls } = await runSetup(fake);

  assert.deepEqual(fake.hooks.map((hook) => hook.name), ["model.request", "retry"]);
  for (const hook of fake.hooks) assert.deepEqual(hook.opts, { providerID: "custom-manual" });
  assert.equal(fake.listCalls(), 0);
  assert.equal(fake.transformCalls(), 0);
  assert.deepEqual(fetchCalls, []);
  assert.equal(cleanup, undefined);
});

test("hooksOnly alone does not enable hooks; turnHandling stays the sole opt-in", async () => {
  for (const options of [{ hooksOnly: true }, { hooksOnly: true, turnHandling: "true" }, { hooksOnly: true, turnHandling: 1 }]) {
    const fake = fakeCtx({
      options: { ...options, port: 8799 },
      providers: [{ id: "antigravity" }],
    });

    const { fetchCalls } = await runSetup(fake);

    assert.deepEqual(fake.hooks, [], `options=${JSON.stringify(options)} must register no hooks`);
    assert.equal(fake.listCalls(), 0, "hooksOnly must not manage the bridge when hooks are off");
    assert.equal(fake.transformCalls(), 0);
    assert.deepEqual(fetchCalls, []);
  }
});

test("registers scoped hooks on the managed provider path too", async () => {
  const token = "fake-token-for-tests";
  const fake = fakeCtx({
    options: { turnHandling: true, port: 8799, tokenFile: path.join(__dirname, "fakes", "no-token") },
    providers: [],
  });
  const { cleanup, fetchCalls } = await runSetup(fake, { fetchImpl: fakeBridgeFetch(token), envToken: token });

  assert.deepEqual(fake.hooks.map((hook) => hook.name), ["model.request", "retry"]);
  for (const hook of fake.hooks) assert.deepEqual(hook.opts, { providerID: "antigravity" });
  assert.equal(fake.transformCalls(), 1);
  assert.equal(fake.adds.length, 1);
  assert.equal(fake.adds[0].info.id, "antigravity");
  assert.deepEqual(fake.adds[0].info.settings, { baseURL: "http://127.0.0.1:8799/v1", apiKey: token });
  assert.deepEqual(fetchCalls, ["http://127.0.0.1:8799/v1/chat/completions", "http://127.0.0.1:8799/health"]);
  assert.equal(cleanup, undefined, "an already-running bridge has no child to stop");
});

test("model.request sets kind and structured-error headers, preserving unrelated headers", async () => {
  const fake = fakeCtx({
    options: { turnHandling: true, port: 8799 },
    providers: [{ id: "antigravity" }],
  });
  await runSetup(fake);
  const hook = fake.hooks.find((candidate) => candidate.name === "model.request");
  assert.ok(hook, "model.request hook was not registered");

  for (const kind of ["primary", "compaction", "title", "generate"]) {
    const event = {
      sessionID: "ses_fake",
      agent: "build",
      kind,
      model: { providerID: "antigravity", modelID: "gemini-4-neon-medium" },
      baseURL: "http://bridge.invalid/v1",
      headers: { "X-Keep-Me": "keep-this", Authorization: "Bearer fake-token-for-tests" },
    };

    await hook.handler(event);

    assert.deepEqual(
      event.headers,
      {
        "X-Keep-Me": "keep-this",
        Authorization: "Bearer fake-token-for-tests",
        "X-Agy-Request-Kind": kind,
        "X-Agy-Structured-Errors": "1",
      },
      `kind=${kind}`,
    );
  }
});

test("retry suppresses only AGY_BRIDGE terminal errors, with no status required", async () => {
  const fake = fakeCtx({
    options: { turnHandling: true, port: 8799 },
    providers: [{ id: "antigravity" }],
  });
  await runSetup(fake);
  const hook = fake.hooks.find((candidate) => candidate.name === "retry");
  assert.ok(hook, "retry hook was not registered");

  const keeps = { retry: true, delay: 4321 };
  const cases = [
    [{ message: "AGY_BRIDGE: 401 unauthorized", status: 401 }, { retry: false }],
    [{ message: "AGY_BRIDGE: 429 rate limited", status: 429 }, { retry: false }],
    [{ message: "AGY_BRIDGE: terminal failure" }, { retry: false }],
    [{ message: "AGY_BRIDGE:terminal failure", status: 401 }, keeps],
    [{ message: "request failed: AGY_BRIDGE: terminal failure", status: 401 }, keeps],
    [{ message: "agy_bridge: terminal failure", status: 401 }, keeps],
    [{ message: "network timeout", status: 503 }, keeps],
    [{}, keeps],
    [{ message: 429 }, keeps],
  ];

  for (const [error, expected] of cases) {
    const event = {
      sessionID: "ses_fake",
      agent: "build",
      model: { providerID: "antigravity", modelID: "gemini-4-neon-medium" },
      attempt: 2,
      error,
      decision: { retry: true, delay: 4321 },
    };

    await hook.handler(event);

    assert.deepEqual(event.decision, expected, `error=${JSON.stringify(error)}`);
  }
});

// SDK smoke suite: runs the PostHog app emulator's browser flows through the
// real posthog-js client (pinned by package-lock.json) in a jsdom window,
// against a running binary.
//
//   POSTHOG_EMULATOR_URL=http://localhost:4114 node smoke.mjs
//
// jsdom's XMLHttpRequest enforces CORS, so a request the emulator's headers
// would block in a browser fails here too. The page origin is
// http://localhost:3000, a different origin from the emulator. Not exercised:
// the CDN snippet, and the extension scripts (session replay, surveys,
// toolbar) that posthog-js loads from the assets host.
//
// Prints one JSON line per case ({sdk, case, pass, detail}) and exits non-zero
// if any case fails. Case names match the other harnesses where the flow is
// the same, so run.sh can put every SDK in one table.
import { readFileSync } from "node:fs";
import { JSDOM } from "jsdom";

const BASE = (process.env.POSTHOG_EMULATOR_URL || "http://localhost:4114").replace(/\/$/, "");
const version = JSON.parse(readFileSync(new URL("./node_modules/posthog-js/package.json", import.meta.url))).version;
const SDK = `posthog-js ${version}`;
const KEY = "phc_sdksmoke000000000000000000000000000000";

const nodeFetch = globalThis.fetch; // admin calls; posthog-js uses XHR below
const dom = new JSDOM("<!doctype html><html><body></body></html>", {
  url: "http://localhost:3000/",
  pretendToBeVisual: true,
});
// jsdom's default user agent is on posthog-js's bot list, which drops events.
Object.defineProperty(dom.window.navigator, "userAgent", {
  get: () => "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
});
for (const k of ["window", "document", "navigator", "location", "localStorage", "sessionStorage", "XMLHttpRequest", "Element", "HTMLElement", "Node", "Event", "CustomEvent", "MutationObserver"]) {
  Object.defineProperty(globalThis, k, { value: dom.window[k], configurable: true, writable: true });
}
// posthog-js waits for the document to finish loading before it starts.
if (dom.window.document.readyState !== "complete") {
  await new Promise((resolve) => dom.window.addEventListener("load", resolve));
}
const { PostHog } = await import("posthog-js");

async function admin(method, path, body) {
  const resp = await nodeFetch(BASE + path, {
    method,
    headers: body ? { "content-type": "application/json" } : {},
    body: body ? JSON.stringify(body) : undefined,
  });
  if (!resp.ok) throw new Error(`${method} ${path}: ${resp.status}`);
  const text = await resp.text();
  return text ? JSON.parse(text) : null;
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function until(what, fn, ms = 8000) {
  const end = Date.now() + ms;
  for (;;) {
    const got = await fn();
    if (got) return got;
    if (Date.now() > end) throw new Error(`timed out waiting for ${what}`);
    await sleep(100);
  }
}
function answer(what, register, ms = 8000) {
  return new Promise((resolve, reject) => {
    register(resolve);
    setTimeout(() => reject(new Error(`timed out waiting for ${what}`)), ms);
  });
}
const assert = (cond, got) => {
  if (!cond) throw new Error(`unexpected: ${JSON.stringify(got)}`);
};

// Each case starts a fresh emulator state and a fresh posthog-js instance.
function init(extra = {}) {
  // init returns the instance to use: a new PostHog is not loaded until then.
  return new PostHog().init(KEY, {
    api_host: BASE,
    api_transport: "XHR",
    persistence: "memory",
    request_batching: false,
    autocapture: false,
    capture_pageview: false,
    capture_pageleave: false,
    disable_session_recording: true,
    disable_surveys: true,
    ...extra,
  });
}

const results = [];
async function run(name, fn) {
  let result;
  try {
    await admin("POST", "/admin/reset");
    await fn();
    result = { pass: true, detail: "" };
  } catch (e) {
    result = { pass: false, detail: `${e?.name ?? "Error"}: ${e?.message ?? e}` };
  }
  results.push({ sdk: SDK, case: name, ...result });
}
// A list with no match can come back as null until it is fixed; poll through it.
const eventsFor = async (query) => (await admin("GET", "/admin/events?" + query)).events ?? [];

await run("capture one event", async () => {
  const ph = init({ advanced_disable_flags: true });
  ph.capture("page_view");
  const events = await until("page_view", async () => {
    const e = await eventsFor("event=page_view");
    return e.length ? e : null;
  });
  assert(events.length === 1 && events[0].distinct_id === ph.get_distinct_id(), events);
});

await run("capture with properties", async () => {
  const ph = init({ advanced_disable_flags: true });
  ph.capture("upgraded", { plan: "pro", seats: 3 });
  const events = await until("upgraded", async () => {
    const e = await eventsFor("event=upgraded");
    return e.length ? e : null;
  });
  assert(events.length === 1 && events[0].properties.plan === "pro", events);
});

// A header no fixed list names: the emulator reflects the preflight's requested
// headers as PostHog does (ph-br-019), so jsdom's CORS-enforcing XHR lets it by.
await run("capture with a custom request header", async () => {
  const ph = init({ advanced_disable_flags: true, request_headers: { "X-Smoke-Custom": "1" } });
  ph.capture("custom_header");
  const events = await until("custom_header", async () => {
    const e = await eventsFor("event=custom_header");
    return e.length ? e : null;
  });
  assert(events.length === 1, events);
});

await run("identify stores person properties", async () => {
  const ph = init({ advanced_disable_flags: true });
  ph.identify("u4", { email: "u4@example.com" });
  const persons = await until("person u4", async () => {
    const p = (await admin("GET", "/admin/persons?distinct_id=u4")).persons ?? [];
    return p.length ? p : null;
  });
  assert(persons.length === 1 && persons[0].properties.email === "u4@example.com", persons);
});

await run("browser boot reads remote config and posts to /i/v0/e/", async () => {
  const ph = init();
  const paths = async () => (await admin("GET", "/admin/requests")).map((r) => `${r.method} ${String(r.path).split("?")[0]}`);
  // Events sent before the config answers go to the SDK's default /e/; the
  // config's analytics.endpoint applies to what is captured after it.
  await until("the remote config request", async () => (await paths()).includes(`GET /array/${KEY}/config`));
  await sleep(300);
  ph.capture("boot_check");
  await until("boot_check", async () => (await eventsFor("event=boot_check")).length);
  assert((await paths()).includes("POST /i/v0/e/"), await paths());
});

await run("remote flag evaluation", async () => {
  await admin("POST", "/admin/seed", {
    feature_flags: [
      { key: "smoke-on", enabled: true, filters: { groups: [{ properties: [], rollout_percentage: 100 }] } },
      { key: "smoke-off", enabled: true, filters: { groups: [{ properties: [], rollout_percentage: 0 }] } },
      { key: "smoke-split", enabled: true, filters: { groups: [{ properties: [], rollout_percentage: 100 }], multivariate: { variants: [{ key: "only", rollout_percentage: 100 }] } } },
    ],
  });
  const ph = init();
  await answer("feature flags", (resolve) => ph.onFeatureFlags(resolve));
  assert(ph.getFeatureFlag("smoke-on") === true, "smoke-on");
  assert(!ph.getFeatureFlag("smoke-off"), "smoke-off");
  assert(ph.getFeatureFlag("smoke-split") === "only", "smoke-split");
});

await run("seed through /admin/seed", async () => {
  await admin("POST", "/admin/seed", {
    feature_flags: [{ key: "seeded-split", enabled: true, filters: { groups: [{ properties: [], rollout_percentage: 100 }], multivariate: { variants: [{ key: "only", rollout_percentage: 100 }] } } }],
    early_access_features: [{ name: "Seeded", stage: "beta", flag_key: "seeded-split" }],
  });
  const ph = init();
  const features = await answer("early access features", (resolve) => ph.getEarlyAccessFeatures(resolve, true));
  assert(features.map((f) => f.name).join() === "Seeded" && features[0].flagKey === "seeded-split", features);
});

for (const r of results) console.log(JSON.stringify(r));
process.exit(results.every((r) => r.pass) ? 0 : 1);

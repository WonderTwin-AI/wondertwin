// SDK smoke suite: runs the PostHog app emulator's flows through the official
// posthog-node SDK (pinned by package-lock.json) against a running binary.
//
//   POSTHOG_EMULATOR_URL=http://localhost:4114 node smoke.mjs
//
// Prints one JSON line per case ({sdk, case, pass, detail}) and exits non-zero
// if any case fails. Case names match go/smoke.go and python/smoke.py so
// run.sh can put every SDK in one table. Each case runs on a freshly reset
// emulator and reads what the SDK sent back through /admin.
import { readFileSync } from "node:fs";
import { PostHog } from "posthog-node";

const BASE = (process.env.POSTHOG_EMULATOR_URL || "http://localhost:4114").replace(/\/$/, "");
const version = JSON.parse(readFileSync(new URL("./node_modules/posthog-node/package.json", import.meta.url))).version;
const SDK = `posthog-node ${version}`;
const KEY = "phc_sdksmoke000000000000000000000000000000";

async function admin(method, path, body) {
  const resp = await fetch(BASE + path, {
    method,
    headers: body ? { "content-type": "application/json" } : {},
    body: body ? JSON.stringify(body) : undefined,
  });
  if (!resp.ok) throw new Error(`${method} ${path}: ${resp.status}`);
  const text = await resp.text();
  return text ? JSON.parse(text) : null;
}

async function seedFlags() {
  for (const body of [
    { key: "smoke-on", filters: { groups: [{ properties: [], rollout_percentage: 100 }] } },
    { key: "smoke-off", filters: { groups: [{ properties: [], rollout_percentage: 0 }] } },
    { key: "smoke-split", filters: { groups: [{ properties: [], rollout_percentage: 100 }], multivariate: { variants: [{ key: "only", rollout_percentage: 100 }] } } },
  ]) {
    const resp = await fetch(BASE + "/api/projects/1/feature_flags/", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(body),
    });
    if (resp.status !== 201) throw new Error(`seed ${body.key}: status ${resp.status}`);
  }
}

const results = [];
async function run(name, fn, options = {}) {
  const errors = [];
  let result;
  try {
    await admin("POST", "/admin/reset");
    // flushAt 1 sends each call at once; shutdown() below drains anything left.
    const client = new PostHog(KEY, { host: BASE, flushAt: 1, flushInterval: 0, ...options });
    client.on("error", (e) => errors.push(String(e)));
    await fn(client);
    await client.shutdown();
    if (errors.length) throw new Error(errors[0]);
    result = { pass: true, detail: "" };
  } catch (e) {
    result = { pass: false, detail: `${e?.name ?? "Error"}: ${e?.message ?? e}` };
  }
  results.push({ sdk: SDK, case: name, ...result });
}
const assert = (cond, got) => {
  if (!cond) throw new Error(`unexpected: ${JSON.stringify(got)}`);
};

await run("capture one event", async (c) => {
  c.capture({ distinctId: "u1", event: "page_view" });
  await c.flush();
  const { events } = await admin("GET", "/admin/events?event=page_view");
  assert(events.length === 1 && events[0].distinct_id === "u1", events);
});

await run("capture with properties", async (c) => {
  c.capture({ distinctId: "u2", event: "upgraded", properties: { plan: "pro", seats: 3 } });
  await c.flush();
  const { events } = await admin("GET", "/admin/events?event=upgraded");
  assert(events.length === 1 && events[0].properties.plan === "pro", events);
});

await run("capture several events", async (c) => {
  for (const n of ["a", "b", "c"]) c.capture({ distinctId: "u3", event: "evt_" + n });
  await c.flush();
  const { events } = await admin("GET", "/admin/events?distinct_id=u3");
  assert(events.length === 3, events);
});

await run("identify stores person properties", async (c) => {
  c.identify({ distinctId: "u4", properties: { email: "u4@example.com" } });
  await c.flush();
  const { persons } = await admin("GET", "/admin/persons?distinct_id=u4");
  assert(persons.length === 1 && persons[0].properties.email === "u4@example.com", persons);
});

await run("alias links two ids", async (c) => {
  c.alias({ distinctId: "u5", alias: "u5-alias" });
  await c.flush();
  const { aliases } = await admin("GET", "/admin/aliases");
  assert(aliases.length === 1 && aliases[0].alias === "u5-alias", aliases);
});

// Remote flag evaluation: POST /flags/?v=2.
await run("remote flag evaluation", async (c) => {
  await seedFlags();
  assert((await c.getFeatureFlag("smoke-on", "u7")) === true, "smoke-on");
  assert((await c.getFeatureFlag("smoke-off", "u7")) === false, "smoke-off");
  assert((await c.getFeatureFlag("smoke-split", "u7")) === "only", "smoke-split");
});

// An inactive flag is left out of the /flags answer (ph-br-023); the SDK reads
// it as off, never as on.
await run("remote evaluation of an inactive flag", async (c) => {
  const resp = await fetch(BASE + "/api/projects/1/feature_flags/", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ key: "smoke-inactive", active: false, filters: { groups: [{ properties: [], rollout_percentage: 100 }] } }),
  });
  if (resp.status !== 201) throw new Error(`seed smoke-inactive: status ${resp.status}`);
  const got = await c.getFeatureFlag("smoke-inactive", "u8");
  assert(got === false || got === undefined, got);
});

// The emulator's own seed call.
await run("seed through /admin/seed", async (c) => {
  await admin("POST", "/admin/seed", {
    feature_flags: [{ key: "seeded-split", enabled: true, filters: { groups: [{ properties: [], rollout_percentage: 100 }], multivariate: { variants: [{ key: "only", rollout_percentage: 100 }] } } }],
    early_access_features: [{ name: "Seeded", stage: "beta", flag_key: "seeded-split" }],
  });
  assert((await c.getFeatureFlag("seeded-split", "u9")) === "only", "seeded-split");
  const listed = await admin("GET", "/api/early_access_features/?token=" + KEY);
  assert(listed.earlyAccessFeatures.map((f) => f.name).join() === "Seeded", listed);
});

// Local evaluation: the SDK polls the definitions with a secret key and
// decides on its own. onlyEvaluateLocally never falls back to POST /flags.
await run("local flag evaluation", async (c) => {
  await seedFlags();
  await c.reloadFeatureFlags();
  for (const [key, want] of [["smoke-on", true], ["smoke-off", false], ["smoke-split", "only"]]) {
    const got = await c.getFeatureFlag(key, "u7", { onlyEvaluateLocally: true });
    if (got !== want) throw new Error(`${key} = ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
  }
}, { personalApiKey: "phx_smoke", featureFlagsPollingInterval: 3_600_000 });

for (const r of results) console.log(JSON.stringify(r));
process.exit(results.every((r) => r.pass) ? 0 : 1);

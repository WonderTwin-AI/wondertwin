// SDK smoke suite: runs the Twilio app emulator's flows through the official
// twilio-node SDK (twilio 6.2.0, pinned by package-lock.json) against a
// running binary. Test-only; run.sh installs it in a scratch copy.
//
//   TWILIO_EMULATOR_URL=http://localhost:4112 node smoke.mjs
//
// Prints one JSON line per case ({sdk, case, pass, detail}) and exits non-zero
// if any case fails. Case names match python/smoke.py.
//
// twilio-node has no base URL variable. baseUrl is set on the four domain
// objects; setting it on a version object (client.api.v2010) does nothing and
// sends requests to the real hosts (compatibility-path.md).
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import twilio from "twilio";

const base = (process.env.TWILIO_EMULATOR_URL ?? "http://localhost:4112").replace(/\/$/, "");
const pkg = JSON.parse(readFileSync(new URL("./node_modules/twilio/package.json", import.meta.url), "utf8"));
assert.equal(pkg.version, "6.2.0", "expected twilio 6.2.0");

const SDK = "twilio-node 6.2.0";
const client = twilio("SK" + "1".repeat(32), "smoke-secret", { accountSid: "AC" + "0".repeat(32) });
for (const product of [client.api, client.messaging, client.verify, client.lookups]) {
  product.baseUrl = base;
}
const results = [];

async function admin(method, path, body) {
  const resp = await fetch(base + path, {
    method,
    headers: body ? { "Content-Type": "application/json" } : {},
    body: body ? JSON.stringify(body) : undefined,
  });
  assert.ok(resp.ok, `${method} ${path} answered ${resp.status}`);
  const text = await resp.text();
  return text ? JSON.parse(text) : null;
}

async function check(name, fn) {
  await admin("POST", "/admin/reset");
  try {
    await fn();
    results.push({ sdk: SDK, case: name, pass: true, detail: "" });
  } catch (e) {
    results.push({ sdk: SDK, case: name, pass: false, detail: String(e?.message ?? e).replace(/\s+/g, " ").slice(0, 300) });
  }
}

// /admin/verifications is the emulator's way to read a Verify code; /admin/otp reads Messages only.
async function codeFor(number) {
  const rows = (await admin("GET", "/admin/verifications?to=" + encodeURIComponent(number))).verifications;
  assert.ok(rows.length > 0, `no verification recorded for ${number}`);
  return rows[rows.length - 1].code;
}

await check("verify: create a service", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "smoke" });
  assert.ok(svc.sid && svc.friendlyName === "smoke", `unexpected service ${svc.sid}`);
});

await check("verify: start a verification and check its code", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "smoke" });
  const started = await client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" });
  assert.equal(started.status, "pending");
  const checked = await client.verify.v2
    .services(svc.sid)
    .verificationChecks.create({ to: "+15005550006", code: await codeFor("+15005550006") });
  assert.ok(checked.status === "approved" && checked.valid, `status ${checked.status} valid ${checked.valid}`);
});

await check("verify: a wrong code stays pending", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "smoke" });
  await client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" });
  const wrong = (await codeFor("+15005550006")) !== "000000" ? "000000" : "111111";
  const checked = await client.verify.v2.services(svc.sid).verificationChecks.create({ to: "+15005550006", code: wrong });
  assert.ok(checked.status === "pending" && !checked.valid, `status ${checked.status} valid ${checked.valid}`);
});

await check("verify: a missing service raises 404 code 20404", async () => {
  await assert.rejects(client.verify.v2.services("VA" + "0".repeat(32)).fetch(), (e) => {
    assert.equal(e.status, 404);
    assert.equal(e.code, 20404);
    return true;
  });
});

await check("verify: a service goes through create, fetch, update, list and delete", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "lifecycle" });
  const other = await client.verify.v2.services.create({ friendlyName: "second" });
  assert.equal((await client.verify.v2.services(svc.sid).fetch()).friendlyName, "lifecycle");
  const updated = await client.verify.v2.services(svc.sid).update({ friendlyName: "renamed", codeLength: 4 });
  assert.ok(updated.friendlyName === "renamed" && updated.codeLength === 4, `${updated.friendlyName} ${updated.codeLength}`);
  const listed = (await client.verify.v2.services.list({ pageSize: 1 })).map((s) => s.sid).sort(); // follows the meta next_page_url
  assert.deepEqual(listed, [svc.sid, other.sid].sort());
  assert.equal(await client.verify.v2.services(svc.sid).remove(), true);
  await assert.rejects(client.verify.v2.services(svc.sid).fetch(), (e) => {
    assert.equal(e.status, 404);
    assert.equal(e.code, 20404);
    return true;
  });
});

await check("verify: service validation answers 400 with Twilio's codes", async () => {
  const auth = "Basic " + Buffer.from("SK" + "1".repeat(32) + ":s").toString("base64");
  const resp = await fetch(base + "/v2/Services", { method: "POST", headers: { Authorization: auth } });
  const body = await resp.json();
  assert.ok(resp.status === 400 && body.code === 20001, `${resp.status} ${JSON.stringify(body)}`);
  assert.equal(body.message, "Missing required parameter FriendlyName in the post body");
  const svc = await client.verify.v2.services.create({ friendlyName: "range" });
  await assert.rejects(client.verify.v2.services(svc.sid).update({ codeLength: 99 }), (e) => {
    assert.equal(e.status, 400);
    assert.equal(e.code, 60200);
    return true;
  });
});

await check("verify: a started verification is pending and can be fetched", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "start" });
  const started = await client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" });
  assert.ok(started.status === "pending" && started.valid === false, `${started.status} ${started.valid}`);
  assert.ok(started.sendCodeAttempts.length === 1 && started.sendCodeAttempts[0].channel === "sms");
  const fetched = await client.verify.v2.services(svc.sid).verifications(started.sid).fetch();
  assert.ok(fetched.sid === started.sid && fetched.status === "pending", `${fetched.sid} ${fetched.status}`);
});

await check("verify: a second start to one number answers 429 code 60203", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "cap" });
  await client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" });
  await assert.rejects(client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" }), (e) => {
    assert.equal(e.status, 429);
    assert.equal(e.code, 60203);
    return true;
  });
});

await check("verify: a verification older than ten minutes answers 404", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "expiry" });
  const started = await client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" });
  await admin("POST", "/admin/time/advance", { duration: "11m" });
  await assert.rejects(client.verify.v2.services(svc.sid).verifications(started.sid).fetch(), (e) => {
    assert.equal(e.status, 404);
    assert.equal(e.code, 20404);
    return true;
  });
});

async function expectError(fn, status, code) {
  await assert.rejects(fn(), (e) => {
    assert.equal(e.status, status);
    assert.equal(e.code, code);
    return true;
  });
}

await check("verify: the sixth wrong check answers 429 code 60202 and the verification reads max_attempts_reached", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "cap" });
  const started = await client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" });
  const wrong = (await codeFor("+15005550006")) !== "000000" ? "000000" : "111111";
  const checks = client.verify.v2.services(svc.sid).verificationChecks;
  for (let i = 0; i < 5; i++) {
    assert.equal((await checks.create({ to: "+15005550006", code: wrong })).status, "pending");
  }
  await expectError(() => checks.create({ to: "+15005550006", code: wrong }), 429, 60202);
  assert.equal((await client.verify.v2.services(svc.sid).verifications(started.sid).fetch()).status, "max_attempts_reached");
});

await check("verify: a canceled verification reads canceled and a check on it answers 404", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "cancel" });
  const started = await client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" });
  const canceled = await client.verify.v2.services(svc.sid).verifications(started.sid).update({ status: "canceled" });
  assert.equal(canceled.status, "canceled");
  assert.equal((await client.verify.v2.services(svc.sid).verifications(started.sid).fetch()).status, "canceled");
  const code = await codeFor("+15005550006");
  await expectError(() => client.verify.v2.services(svc.sid).verificationChecks.create({ to: "+15005550006", code }), 404, 20404);
});

await check("verify: an approved verification answers 404 on fetch, check and cancel", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "approved" });
  const started = await client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" });
  const code = await codeFor("+15005550006");
  const approved = await client.verify.v2.services(svc.sid).verificationChecks.create({ to: "+15005550006", code });
  assert.ok(approved.status === "approved" && approved.valid === true, `${approved.status} ${approved.valid}`);
  await expectError(() => client.verify.v2.services(svc.sid).verifications(started.sid).fetch(), 404, 20404);
  await expectError(() => client.verify.v2.services(svc.sid).verificationChecks.create({ to: "+15005550006", code }), 404, 20404);
  await expectError(() => client.verify.v2.services(svc.sid).verifications(started.sid).update({ status: "canceled" }), 404, 20404);
});

await check("verify: a verification can be approved by an update", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "update-approve" });
  const started = await client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" });
  const approved = await client.verify.v2.services(svc.sid).verifications(started.sid).update({ status: "approved" });
  assert.ok(approved.status === "approved" && approved.valid === true, `${approved.status} ${approved.valid}`);
});

await check("an unrouted path answers a JSON 404 with no credential", async () => {
  const resp = await fetch(base + "/2010-04-01/Nothing.json");
  const body = await resp.json();
  assert.ok(resp.status === 404 && body.code === 20404 && body.status === 404, `${resp.status} ${JSON.stringify(body)}`);
  assert.equal(resp.headers.get("x-twilio-error-code"), "20404");
  assert.ok(resp.headers.get("twilio-request-id").startsWith("RQ"));
});

await check("SIDs are a prefix and 32 hex characters, dates are in each product's format", async () => {
  const svc = await client.verify.v2.services.create({ friendlyName: "shapes" });
  const started = await client.verify.v2.services(svc.sid).verifications.create({ to: "+15005550006", channel: "sms" });
  for (const [sid, prefix] of [[svc.sid, "VA"], [started.sid, "VE"], [svc.accountSid, "AC"]]) {
    assert.match(sid, new RegExp(`^${prefix}[0-9a-f]{32}$`));
  }
  // Verify v2 sends ISO 8601 UTC with a Z suffix, which the SDK parses to a Date.
  assert.ok(svc.dateCreated instanceof Date && !Number.isNaN(svc.dateCreated.getTime()), `date ${svc.dateCreated}`);
  const auth = "Basic " + Buffer.from("SK" + "1".repeat(32) + ":s").toString("base64");
  const raw = await (await fetch(base + "/v2/Services/" + svc.sid, { headers: { Authorization: auth } })).json();
  assert.match(raw.date_created, /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/);
  const mg = await client.messaging.v1.services.create({ friendlyName: "mg" });
  assert.match(mg.sid, /^MG[0-9a-f]{32}$/);
});

for (const r of results) console.log(JSON.stringify(r));
process.exit(results.every((r) => r.pass) ? 0 : 1);

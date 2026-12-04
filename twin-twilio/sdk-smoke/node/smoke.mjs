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

async function admin(method, path) {
  const resp = await fetch(base + path, { method });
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

await check("an unrouted path answers a JSON 404 with no credential", async () => {
  const resp = await fetch(base + "/2010-04-01/Nothing.json");
  const body = await resp.json();
  assert.ok(resp.status === 404 && body.code === 20404 && body.status === 404, `${resp.status} ${JSON.stringify(body)}`);
  assert.equal(resp.headers.get("x-twilio-error-code"), "20404");
  assert.ok(resp.headers.get("twilio-request-id").startsWith("RQ"));
});

for (const r of results) console.log(JSON.stringify(r));
process.exit(results.every((r) => r.pass) ? 0 : 1);

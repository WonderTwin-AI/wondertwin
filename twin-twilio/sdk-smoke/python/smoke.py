"""SDK smoke suite: runs the Twilio app emulator's flows through the official
twilio-python SDK (twilio 9.12.0, pinned by uv.lock) against a running binary.

    TWILIO_EMULATOR_URL=http://localhost:4112 uv run smoke.py

Prints one JSON line per case ({"sdk","case","pass","detail"}) and exits
non-zero if any case fails. Case names match node/smoke.mjs so run.sh can put
both SDKs in one table.

twilio-python has no base URL variable. Each product client (api, messaging,
verify, lookups) carries its own host, so all four are pointed at the one
emulator origin (compatibility-path.md, "Verified re-targeting").
"""

import json
import os
import sys

import requests
from twilio.base.exceptions import TwilioRestException
from twilio.rest import Client

BASE = os.environ.get("TWILIO_EMULATOR_URL", "http://localhost:4112").rstrip("/")
SDK = "twilio-python 9.12.0"
ACCOUNT_SID = "AC" + "0" * 32
API_KEY_SID = "SK" + "1" * 32

client = Client(API_KEY_SID, "smoke-secret", ACCOUNT_SID)
for product in (client.api, client.messaging, client.verify, client.lookups):
    product.base_url = BASE

results = []


def admin(method, path):
    resp = requests.request(method, BASE + path, timeout=10)
    resp.raise_for_status()
    return resp.json() if resp.content else None


def case(name):
    def wrap(fn):
        admin("POST", "/admin/reset")
        try:
            fn()
            results.append({"sdk": SDK, "case": name, "pass": True, "detail": ""})
        except Exception as e:  # noqa: BLE001 - every failure becomes a row
            results.append({"sdk": SDK, "case": name, "pass": False, "detail": f"{type(e).__name__}: {e}"})
        return fn
    return wrap


def code_for(number):
    # /admin/verifications is the emulator's way to read a Verify code; /admin/otp reads Messages only.
    rows = admin("GET", "/admin/verifications?to=" + requests.utils.quote(number, safe=""))["verifications"]
    assert rows, f"no verification recorded for {number}"
    return rows[-1]["code"]


@case("verify: create a service")
def _():
    svc = client.verify.v2.services.create(friendly_name="smoke")
    assert svc.sid and svc.friendly_name == "smoke", f"unexpected service {svc.sid!r}"


@case("verify: start a verification and check its code")
def _():
    svc = client.verify.v2.services.create(friendly_name="smoke")
    started = client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    assert started.status == "pending", f"status {started.status!r}"
    checked = client.verify.v2.services(svc.sid).verification_checks.create(to="+15005550006", code=code_for("+15005550006"))
    assert checked.status == "approved" and checked.valid, f"status {checked.status!r} valid {checked.valid!r}"


@case("verify: a wrong code stays pending")
def _():
    svc = client.verify.v2.services.create(friendly_name="smoke")
    client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    wrong = "000000" if code_for("+15005550006") != "000000" else "111111"
    checked = client.verify.v2.services(svc.sid).verification_checks.create(to="+15005550006", code=wrong)
    assert checked.status == "pending" and not checked.valid, f"status {checked.status!r} valid {checked.valid!r}"


@case("verify: a missing service raises 404 code 20404")
def _():
    try:
        client.verify.v2.services("VA" + "0" * 32).fetch()
    except TwilioRestException as e:
        assert e.status == 404 and e.code == 20404, f"status {e.status} code {e.code}"
        return
    raise AssertionError("fetch of a missing service did not raise")


@case("an unrouted path answers a JSON 404 with no credential")
def _():
    resp = requests.get(BASE + "/2010-04-01/Nothing.json", timeout=10)
    body = resp.json()
    assert resp.status_code == 404 and body["code"] == 20404 and body["status"] == 404, f"{resp.status_code} {body!r}"
    assert resp.headers["X-Twilio-Error-Code"] == "20404" and resp.headers["Twilio-Request-Id"].startswith("RQ")


for r in results:
    print(json.dumps(r))
sys.exit(0 if all(r["pass"] for r in results) else 1)

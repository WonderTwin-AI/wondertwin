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
import re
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


def admin(method, path, body=None):
    resp = requests.request(method, BASE + path, json=body, timeout=10)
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


@case("verify: a service goes through create, fetch, update, list and delete")
def _():
    svc = client.verify.v2.services.create(friendly_name="lifecycle")
    other = client.verify.v2.services.create(friendly_name="second")
    assert client.verify.v2.services(svc.sid).fetch().friendly_name == "lifecycle"
    updated = client.verify.v2.services(svc.sid).update(friendly_name="renamed", code_length=4)
    assert updated.friendly_name == "renamed" and updated.code_length == 4, f"{updated.friendly_name!r} {updated.code_length!r}"
    listed = {s.sid for s in client.verify.v2.services.list(page_size=1)}  # follows the meta next_page_url
    assert listed == {svc.sid, other.sid}, f"listed {sorted(listed)}"
    assert client.verify.v2.services(svc.sid).delete() is True
    try:
        client.verify.v2.services(svc.sid).fetch()
    except TwilioRestException as e:
        assert e.status == 404 and e.code == 20404, f"status {e.status} code {e.code}"
        return
    raise AssertionError("fetch of a deleted service did not raise")


@case("verify: service validation answers 400 with Twilio's codes")
def _():
    resp = requests.post(BASE + "/v2/Services", data={}, auth=(API_KEY_SID, "s"), timeout=10)
    body = resp.json()
    assert resp.status_code == 400 and body["code"] == 20001, f"{resp.status_code} {body!r}"
    assert body["message"] == "Missing required parameter FriendlyName in the post body", body["message"]
    svc = client.verify.v2.services.create(friendly_name="range")
    try:
        client.verify.v2.services(svc.sid).update(code_length=99)
    except TwilioRestException as e:
        assert e.status == 400 and e.code == 60200, f"status {e.status} code {e.code}"
        return
    raise AssertionError("an out of range CodeLength did not raise")


@case("verify: a started verification is pending and can be fetched")
def _():
    svc = client.verify.v2.services.create(friendly_name="start")
    started = client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    assert started.status == "pending" and started.valid is False, f"{started.status!r} {started.valid!r}"
    assert len(started.send_code_attempts) == 1 and started.send_code_attempts[0]["channel"] == "sms"
    fetched = client.verify.v2.services(svc.sid).verifications(started.sid).fetch()
    assert fetched.sid == started.sid and fetched.status == "pending", f"{fetched.sid!r} {fetched.status!r}"


@case("verify: a second start to one number answers 429 code 60203")
def _():
    svc = client.verify.v2.services.create(friendly_name="cap")
    client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    try:
        client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    except TwilioRestException as e:
        assert e.status == 429 and e.code == 60203, f"status {e.status} code {e.code}"
        return
    raise AssertionError("a second start did not raise")


@case("verify: a verification older than ten minutes answers 404")
def _():
    svc = client.verify.v2.services.create(friendly_name="expiry")
    started = client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    admin("POST", "/admin/time/advance", {"duration": "11m"})
    try:
        client.verify.v2.services(svc.sid).verifications(started.sid).fetch()
    except TwilioRestException as e:
        assert e.status == 404 and e.code == 20404, f"status {e.status} code {e.code}"
        return
    raise AssertionError("an aged verification did not raise")


def expect_error(fn, status, code):
    try:
        fn()
    except TwilioRestException as e:
        assert e.status == status and e.code == code, f"status {e.status} code {e.code}"
        return
    raise AssertionError(f"expected {status} code {code}, nothing raised")


@case("verify: the sixth wrong check answers 429 code 60202 and the verification reads max_attempts_reached")
def _():
    svc = client.verify.v2.services.create(friendly_name="cap")
    started = client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    wrong = "000000" if code_for("+15005550006") != "000000" else "111111"
    checks = client.verify.v2.services(svc.sid).verification_checks
    for _ in range(5):
        assert checks.create(to="+15005550006", code=wrong).status == "pending"
    expect_error(lambda: checks.create(to="+15005550006", code=wrong), 429, 60202)
    assert client.verify.v2.services(svc.sid).verifications(started.sid).fetch().status == "max_attempts_reached"


@case("verify: a canceled verification reads canceled and a check on it answers 404")
def _():
    svc = client.verify.v2.services.create(friendly_name="cancel")
    started = client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    canceled = client.verify.v2.services(svc.sid).verifications(started.sid).update(status="canceled")
    assert canceled.status == "canceled", canceled.status
    assert client.verify.v2.services(svc.sid).verifications(started.sid).fetch().status == "canceled"
    expect_error(lambda: client.verify.v2.services(svc.sid).verification_checks.create(to="+15005550006", code=code_for("+15005550006")), 404, 20404)


@case("verify: an approved verification answers 404 on fetch, check and cancel")
def _():
    svc = client.verify.v2.services.create(friendly_name="approved")
    started = client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    code = code_for("+15005550006")
    approved = client.verify.v2.services(svc.sid).verification_checks.create(to="+15005550006", code=code)
    assert approved.status == "approved" and approved.valid is True, f"{approved.status!r} {approved.valid!r}"
    expect_error(lambda: client.verify.v2.services(svc.sid).verifications(started.sid).fetch(), 404, 20404)
    expect_error(lambda: client.verify.v2.services(svc.sid).verification_checks.create(to="+15005550006", code=code), 404, 20404)
    expect_error(lambda: client.verify.v2.services(svc.sid).verifications(started.sid).update(status="canceled"), 404, 20404)


@case("verify: a verification can be approved by an update")
def _():
    svc = client.verify.v2.services.create(friendly_name="update-approve")
    started = client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    approved = client.verify.v2.services(svc.sid).verifications(started.sid).update(status="approved")
    assert approved.status == "approved" and approved.valid is True, f"{approved.status!r} {approved.valid!r}"


@case("an unrouted path answers a JSON 404 with no credential")
def _():
    resp = requests.get(BASE + "/2010-04-01/Nothing.json", timeout=10)
    body = resp.json()
    assert resp.status_code == 404 and body["code"] == 20404 and body["status"] == 404, f"{resp.status_code} {body!r}"
    assert resp.headers["X-Twilio-Error-Code"] == "20404" and resp.headers["Twilio-Request-Id"].startswith("RQ")


@case("SIDs are a prefix and 32 hex characters, dates are in each product's format")
def _():
    svc = client.verify.v2.services.create(friendly_name="shapes")
    started = client.verify.v2.services(svc.sid).verifications.create(to="+15005550006", channel="sms")
    for sid, prefix in ((svc.sid, "VA"), (started.sid, "VE"), (svc.account_sid, "AC")):
        assert re.fullmatch(prefix + "[0-9a-f]{32}", sid), f"{sid!r} is not {prefix} plus 32 hex"
    # Verify v2 sends ISO 8601 UTC with a Z suffix, which the SDK parses to an aware datetime.
    assert svc.date_created.tzinfo is not None and started.date_created.tzinfo is not None
    raw = requests.get(BASE + "/v2/Services/" + svc.sid, auth=(API_KEY_SID, "s"), timeout=10).json()
    assert re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z", raw["date_created"]), raw["date_created"]
    mg = requests.post(BASE + "/v1/Services", data={"FriendlyName": "mg"}, auth=(API_KEY_SID, "s"), timeout=10).json()
    assert re.fullmatch("MG[0-9a-f]{32}", mg["sid"]) and mg["date_created"].endswith("Z"), mg


for r in results:
    print(json.dumps(r))
sys.exit(0 if all(r["pass"] for r in results) else 1)

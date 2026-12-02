"""SDK smoke suite: runs the PostHog app emulator's capture flows through the
official posthog-python SDK (posthog 7.91.1, pinned by uv.lock) against a
running binary.

    POSTHOG_EMULATOR_URL=http://localhost:4114 uv run smoke.py

Prints one JSON line per case ({"sdk","case","pass","detail"}) and exits
non-zero if any case fails. Case names match the other harnesses so run.sh can
put every SDK in one table. Each case runs on a freshly reset emulator and reads what the
SDK sent back through /admin.
"""

import json
import os
import sys

import requests
from posthog import Posthog

BASE = os.environ.get("POSTHOG_EMULATOR_URL", "http://localhost:4114").rstrip("/")
SDK = "posthog-python 7.91.1"
KEY = "phc_sdksmoke000000000000000000000000000000"

results = []


def admin(method, path):
    resp = requests.request(method, BASE + path, timeout=10)
    resp.raise_for_status()
    return resp.json() if resp.content else None


def client(errors, **extra):
    # sync_mode sends each call before it returns, so a failure surfaces here.
    opts = {"enable_local_evaluation": False}
    opts.update(extra)
    return Posthog(KEY, host=BASE, sync_mode=True,
                   on_error=lambda e, batch: errors.append(str(e)), **opts)


def case(name, **extra):
    def wrap(fn):
        errors = []
        try:
            admin("POST", "/admin/reset")
            c = client(errors, **extra)
            fn(c)
            c.shutdown()
            if errors:
                raise RuntimeError(errors[0])
            results.append({"sdk": SDK, "case": name, "pass": True, "detail": ""})
        except Exception as e:  # noqa: BLE001 - every failure becomes a row
            results.append({"sdk": SDK, "case": name, "pass": False, "detail": f"{type(e).__name__}: {e}"})
        return fn
    return wrap


@case("capture one event")
def _(c):
    c.capture("page_view", distinct_id="u1")
    got = admin("GET", "/admin/events?event=page_view")["events"]
    assert len(got) == 1 and got[0]["distinct_id"] == "u1", got


@case("capture with properties")
def _(c):
    c.capture("upgraded", distinct_id="u2", properties={"plan": "pro", "seats": 3})
    got = admin("GET", "/admin/events?event=upgraded")["events"]
    assert len(got) == 1 and got[0]["properties"].get("plan") == "pro", got


@case("capture several events")
def _(c):
    for name in ("a", "b", "c"):
        c.capture("evt_" + name, distinct_id="u3")
    got = admin("GET", "/admin/events?distinct_id=u3")["events"]
    assert len(got) == 3, got


@case("identify stores person properties")
def _(c):
    c.capture("$identify", distinct_id="u4", properties={"$set": {"email": "u4@example.com"}})
    got = admin("GET", "/admin/persons?distinct_id=u4")["persons"]
    assert len(got) == 1 and got[0]["properties"].get("email") == "u4@example.com", got


@case("alias links two ids")
def _(c):
    c.alias("u5", "u5-alias")
    got = admin("GET", "/admin/aliases")["aliases"]
    assert len(got) == 1 and got[0]["alias"] == "u5-alias", got


@case("inspect person ids and groups")
def _(c):
    c.capture("$identify", distinct_id="u8", properties={"$set": {"plan": "pro"}})
    c.alias("u8", "u8-old")
    c.group_identify("org", "acme", {"name": "Acme"})
    persons = admin("GET", "/admin/persons?distinct_id=u8-old")["persons"]
    assert len(persons) == 1 and persons[0]["distinct_ids"] == ["u8", "u8-old"], persons
    groups = admin("GET", "/admin/groups?type=org&key=acme")["groups"]
    assert len(groups) == 1 and groups[0]["properties"].get("name") == "Acme", groups


# Capture v1 is opt-in (POST /i/v1/analytics/events, Bearer auth, four
# PostHog-* headers). The same event must read back as on the legacy route.
def _v1_view(c):
    c.capture("v1_view", distinct_id="u6", properties={"plan": "pro"})
    got = admin("GET", "/admin/events?event=v1_view")["events"]
    assert len(got) == 1 and got[0]["distinct_id"] == "u6" and got[0]["properties"].get("plan") == "pro", got


case("capture v1", capture_mode="v1")(_v1_view)
case("capture v1 with gzip", capture_mode="v1", capture_compression="gzip")(_v1_view)


# Remote flag evaluation: POST /flags/?v=2. Flags are created through the
# Management API, as a test would seed them, and evaluated by the SDK.
def _seed_flags():
    for body in (
        {"key": "smoke-on", "filters": {"groups": [{"properties": [], "rollout_percentage": 100}]}},
        {"key": "smoke-off", "filters": {"groups": [{"properties": [], "rollout_percentage": 0}]}},
        {"key": "smoke-split", "filters": {
            "groups": [{"properties": [], "rollout_percentage": 100}],
            "multivariate": {"variants": [{"key": "only", "rollout_percentage": 100}]}}},
    ):
        requests.post(BASE + "/api/projects/1/feature_flags/", json=body, timeout=10).raise_for_status()


@case("remote flag evaluation")
def _(c):
    _seed_flags()
    assert c.get_feature_flag("smoke-on", "u7") is True, c.get_feature_flag("smoke-on", "u7")
    assert c.get_feature_flag("smoke-off", "u7") is False, c.get_feature_flag("smoke-off", "u7")
    assert c.get_feature_flag("smoke-split", "u7") == "only", c.get_feature_flag("smoke-split", "u7")


# The emulator's own seed call: one POST /admin/seed sets up flags and early
# access features without the Management routes.
@case("seed through /admin/seed")
def _(c):
    requests.post(BASE + "/admin/seed", timeout=10, json={
        "feature_flags": [{"key": "seeded-split", "enabled": True, "filters": {
            "groups": [{"properties": [], "rollout_percentage": 100}],
            "multivariate": {"variants": [{"key": "only", "rollout_percentage": 100}]}}}],
        "early_access_features": [{"name": "Seeded", "stage": "beta", "flag_key": "seeded-split"}],
    }).raise_for_status()
    got = c.get_feature_flag("seeded-split", "u9")
    assert got == "only", got
    listed = requests.get(BASE + "/api/early_access_features/?token=" + KEY, timeout=10).json()
    assert [f["name"] for f in listed["earlyAccessFeatures"]] == ["Seeded"], listed


# Local flag evaluation: the SDK polls GET /flags/definitions with a personal
# API key and decides on its own. Only-evaluate-locally never falls back to
# POST /flags, so a pass means the definitions alone were enough.
def _local(c):
    _seed_flags()
    c.load_feature_flags()
    for key, want in (("smoke-on", True), ("smoke-off", False), ("smoke-split", "only")):
        got = c.get_feature_flag(key, "u7", only_evaluate_locally=True)
        assert got == want, f"{key} = {got!r}, want {want!r}"


case("local flag evaluation", enable_local_evaluation=True,
     personal_api_key="phx_smoke", poll_interval=3600)(_local)


for r in results:
    print(json.dumps(r))
sys.exit(0 if all(r["pass"] for r in results) else 1)

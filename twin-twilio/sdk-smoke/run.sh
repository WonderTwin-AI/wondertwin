#!/usr/bin/env bash
# SDK smoke suite for the Twilio app emulator.
#
# Builds twin-twilio, starts it the way lstk launches an app emulator
# (--port=N, ready when GET /admin/health returns {"status":"ok"}), and runs
# the same cases through two official SDKs:
#
#   python/  twilio-python 9.12.0, pinned by uv.lock
#   node/    twilio-node 6.2.0, pinned by package-lock.json
#
# Both SDKs have no base URL variable, so each smoke file points the four
# product clients (api, messaging, verify, lookups) at the emulator origin.
#
# Test-only: nothing here is part of the Go build. SDKs are installed into
# scratch space, never into the tree.
#
#   twin-twilio/sdk-smoke/run.sh             # build and run against a fresh binary
#   BINARY=/path/to/twin-twilio run.sh       # run against an existing binary
#   PORT=4112 run.sh                         # choose the port (default 4112)
#   ALLOW_SKIP=1 run.sh                      # exit 0 when an SDK could not run
#
# Needs go, uv and node (with npm). An SDK whose toolchain is missing, or whose
# install fails (for example offline), is reported as "skipped" with the reason
# and is never counted as a pass. A skip makes the run exit non-zero unless
# ALLOW_SKIP=1. Prints a markdown pass/fail table.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
port="${PORT:-4112}"
base="http://localhost:$port"
work="$(mktemp -d)"
trap 'kill "${pid:-0}" 2>/dev/null || true; rm -rf "$work"' EXIT

if curl -s --max-time 2 "$base/admin/health" >/dev/null 2>&1; then
  echo "port $port is already in use" >&2
  exit 1
fi

binary="${BINARY:-}"
if [ -z "$binary" ]; then
  binary="$work/twin-twilio"
  (cd "$repo" && go build -o "$binary" ./twin-twilio/cmd/twin-twilio)
fi

"$binary" --port="$port" >"$work/emulator.log" 2>&1 &
pid=$!
for _ in $(seq 1 50); do
  if [ "$(curl -s "$base/admin/health" || true)" = '{"status":"ok"}' ]; then break; fi
  sleep 0.1
done
if [ "$(curl -s "$base/admin/health" || true)" != '{"status":"ok"}' ]; then
  echo "app emulator did not become healthy on $base" >&2
  cat "$work/emulator.log" >&2
  exit 1
fi

results="$work/results.jsonl"
skips="$work/skips.jsonl"
: >"$results"; : >"$skips"
status=0

skip() { # sdk label, reason
  python3 -c 'import json,sys; print(json.dumps({"sdk": sys.argv[1], "reason": sys.argv[2]}))' "$1" "$2" >>"$skips"
}

if ! command -v uv >/dev/null 2>&1; then
  skip "twilio-python 9.12.0" "uv is not installed"
elif ! (cd "$here/python" && UV_PROJECT_ENVIRONMENT="$work/venv" uv sync --quiet --frozen) 2>"$work/python-install.log"; then
  skip "twilio-python 9.12.0" "install failed (offline?): $(tail -n 1 "$work/python-install.log")"
else
  (cd "$here/python" && UV_PROJECT_ENVIRONMENT="$work/venv" TWILIO_EMULATOR_URL="$base" uv run --quiet --frozen smoke.py >>"$results") 2>"$work/python.log" || status=1
fi

mkdir -p "$work/node"
cp "$here/node/package.json" "$here/node/package-lock.json" "$here/node/smoke.mjs" "$work/node/"
if ! command -v node >/dev/null 2>&1 || ! command -v npm >/dev/null 2>&1; then
  skip "twilio-node 6.2.0" "node or npm is not installed"
elif ! (cd "$work/node" && npm ci --no-audit --no-fund --loglevel=error >/dev/null) 2>"$work/node-install.log"; then
  skip "twilio-node 6.2.0" "install failed (offline?): $(tail -n 1 "$work/node-install.log")"
else
  (cd "$work/node" && TWILIO_EMULATOR_URL="$base" node smoke.mjs >>"$results") 2>"$work/node.log" || status=1
fi

python3 - "$results" "$skips" <<'PY' || status=1
import json, sys
sdks = ["twilio-python 9.12.0", "twilio-node 6.2.0"]
skipped = {}
for line in open(sys.argv[2]):
    if line.strip():
        s = json.loads(line)
        skipped[s["sdk"]] = s["reason"]
rows = {}
for line in open(sys.argv[1]):
    if line.strip():
        r = json.loads(line)
        cell = "n/a" if r["pass"] is None else "pass" if r["pass"] else "FAIL: " + r["detail"].replace("|", "/")
        rows.setdefault(r["case"], {})[r["sdk"]] = cell
print("| Case | " + " | ".join(sdks) + " |")
print("|---|" + "---|" * len(sdks))
for case, got in rows.items():
    print(f"| {case} | " + " | ".join(got.get(s, "skipped" if s in skipped else "not run") for s in sdks) + " |")
for s, why in skipped.items():
    print(f"\nSKIPPED {s}: {why}")
cells = [got.get(s, "not run") for got in rows.values() for s in sdks if s not in skipped]
cells = [c for c in cells if c != "n/a"]
passed = sum(c == "pass" for c in cells)
print(f"\n{passed}/{len(cells)} passed" + (f", {len(skipped)} SDK(s) skipped" if skipped else ""))
if skipped:
    import os
    if os.environ.get("ALLOW_SKIP") != "1":
        sys.exit(1)
    sys.exit(0 if passed == len(cells) else 1)
sys.exit(0 if cells and passed == len(cells) else 1)
PY

if [ "$status" -ne 0 ]; then
  echo "--- twilio-python log"; tail -n 40 "$work/python.log" 2>/dev/null || true
  echo "--- twilio-node log"; tail -n 40 "$work/node.log" 2>/dev/null || true
fi
exit "$status"

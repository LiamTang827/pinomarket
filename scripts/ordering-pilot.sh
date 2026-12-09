#!/bin/sh
set -eu
umask 077

# Run five validator bundles on loopback. For concurrent runs, choose separate
# directories and non-overlapping PINO_BASE_PORT and PINO_API_PORT ranges.
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
output=${1:-runs/ordering-pilot}
if [ "$#" -gt 1 ] || [ -e "$output" ] || [ -L "$output" ]; then
  echo "Usage: $0 [new-output-directory]" >&2
  exit 1
fi
command -v python3 >/dev/null || { echo "Python 3 is required for the demo assertions." >&2; exit 1; }
mkdir -p bin "$(dirname -- "$output")"
./scripts/go.sh build -o bin/pinocchio ./cmd/pinocchio
binary="$root/bin/pinocchio"
# Linux routes all of 127/8 to loopback by default. macOS typically configures
# just 127.0.0.1, so use index-specific ports on that address there.
case $(uname -s) in
  Linux) validators='node-1=127.0.0.1,node-2=127.0.0.2,node-3=127.0.0.3,node-4=127.0.0.4,node-5=127.0.0.5' ;;
  *) validators='node-1=127.0.0.1,node-2=127.0.0.1,node-3=127.0.0.1,node-4=127.0.0.1,node-5=127.0.0.1' ;;
esac
"$binary" network pilot-init -dir "$output" -validators "$validators" \
  -base-port "${PINO_BASE_PORT:-26656}" -api-port "${PINO_API_PORT:-28000}" \
  -window-blocks 30 -block-interval 300ms -ordering aion -ingress software

observer="$output/observer"
mkdir "$observer"
# Pin a trusted public manifest before processing orders; the observer never
# receives a client wallet, validator config, or private consensus directory.
cp "$output/public/manifest.json" "$observer/manifest.json"
chmod 400 "$observer/manifest.json"

pids=""
stop_validators() {
  for pid in $pids; do kill -TERM "$pid" 2>/dev/null || true; done
  for pid in $pids; do wait "$pid" 2>/dev/null || true; done
  pids=""
}
trap stop_validators EXIT
trap 'exit 1' HUP INT TERM
for name in node-1 node-2 node-3 node-4 node-5; do
  node="$output/validators/$name"
  "$binary" network node -config "$node/node.json" >"$node/node.log" 2>&1 &
  pids="$pids $!"
done
"$binary" network ready -dir "$output/public" -timeout 60s
"$binary" network open -dir "$output/public" >"$output/round.json"

# Two wallets compete for one ten-share listing. Send Bob's order first;
# the manifest specifies how eligible packets within this round are ordered.
# The POSIX clock has a common origin across these two Python processes.
monotonic_seconds() { python3 -c 'import time; print(time.clock_gettime(time.CLOCK_MONOTONIC))'; }
started=$(monotonic_seconds)
for trader in bob alice; do
  client="$output/clients/$trader"
  "$binary" network submit -dir "$client" -owner "$trader" -quantity 7 \
    -limit 60 -nonce 0 -out "$client/receipt.json"
  cp "$client/receipt.json" "$observer/$trader-receipt.json"
done
"$binary" network wait -dir "$output/public" -processed 2 -timeout 120s >"$output/status.json"
observed=$(monotonic_seconds)
for trader in bob alice; do
  "$binary" network order-proof -dir "$output/public" -receipt "$observer/$trader-receipt.json" \
    -out "$observer/$trader-proof.json" -timeout 60s >"$output/$trader-export.json"
done

stop_validators
for trader in bob alice; do
  "$binary" network verify-order-proof -dir "$observer" -proof "$observer/$trader-proof.json" \
    -receipt "$observer/$trader-receipt.json" >"$observer/$trader-result.json"
done
python3 - "$observer" "$started" "$observed" <<'PY'
import json
import sys
from pathlib import Path

observer = Path(sys.argv[1])

def read(name):
    return json.loads((observer / name).read_text())

def require(condition, message):
    if not condition:
        sys.exit(message)

manifest = read("manifest.json")
expected_quorum = manifest["policy"]["quorum"]
rounds = set()
verified = []
for trader in ("bob", "alice"):
    receipt = read(f"{trader}-receipt.json")
    result = read(f"{trader}-result.json")
    rounds.add(receipt["packet"]["header"]["round"])
    require(result["verified"] and result["network_context"] == manifest["context"],
            f"Unverified receipt or wrong network for {trader}")
    require(result["order_ref"] == f"{trader}:0" and result["promises"] >= expected_quorum,
            f"Wrong order or insufficient signed promises for {trader}")
    print(f"{trader}: client observed admission quorum after {receipt['quorum_ms']:.1f} ms.")
    verified.append(result)

first, second = sorted(verified, key=lambda entry: entry["position"])
require(len(rounds) == 1 and first["lock_id"] == second["lock_id"], "Orders should share one round and lock")
require([first["position"], second["position"]] == [1, 2], "Expected the first two positions in the lock")
for entry, status, fill in [(first, "filled", 7), (second, "partially_filled", 3)]:
    execution = entry["result"]
    require(execution["order"] == entry["order_ref"] and execution["status"] == status
            and execution["filled"] == fill and execution["cost_cents"] == 60 * fill,
            f"Unexpected execution result for {entry['order_ref']}")
    print(f"Verified offline: position {entry['position']}, {entry['order_ref']}, "
          f"{status}, {fill} shares, {execution['cost_cents']} demo cents.")
print(f"Local time from starting the first submission to observing both results: "
      f"{float(sys.argv[3]) - float(sys.argv[2]):.2f} s.")
PY
printf 'Public observer files: %s\n' "$observer"

"""Record signed, local two-buyer trials for the market catalogue."""
import argparse
import json
import re
import signal
import tempfile
import threading
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from evidence import load_evidence
from pilot import _publish, run_pilot


REPO = Path(__file__).resolve().parents[1]
CATALOG = REPO / "showcase/web/markets.json"
OUTPUT = REPO / "examples/markets"
FILES = ("manifest.json", "alice-proof.json")


def matches(directory, market):
    """Do not resume from a partial copy or from a different event."""
    try:
        load_evidence(REPO, market, directory)
        return True
    except (FileNotFoundError, ValueError, KeyError, TypeError, IndexError):
        return False


def record(index, market, args, stop):
    slug, price, nodes = market["id"], market["yes"], market["nodes"]
    destination = OUTPUT / slug

    def report(message):
        print(f"[{slug}] {message}", flush=True)

    if not args.force and matches(destination, market):
        report("already recorded")
        return True
    # Each market gets its own port range. For ten validators the P2P and
    # RPC offsets end at 91 and the application APIs occupy 100 through 109.
    base = args.base_port + 128 * index
    for attempt in range(args.retries + 1):
        if stop.is_set():
            return False
        report(f"attempt {attempt + 1}, {nodes} validators, YES at {price} cents")
        try:
            # Each attempt has a fresh network. Never copy the run directory,
            # which holds private wallets, validator keys and decryption shares.
            with tempfile.TemporaryDirectory(prefix="pinomarket-trial-") as tmp:
                run_pilot(REPO, Path(tmp), 7, price, lambda state: report(state["stage"]), stop,
                          listing=slug, price=price, nodes=nodes, alice_first=index % 2 == 0,
                          ports=(base, base + 100))
                public = Path(tmp) / "public-artifacts"
                if not matches(public, market):
                    raise ValueError("verified trial does not match the market catalogue")
                destination.mkdir(parents=True, exist_ok=True)
                for name in FILES:
                    _publish(public / name, destination / name)
            report("saved both public files")
            return True
        except (OSError, ValueError, RuntimeError) as error:
            report(f"failed: {error}")
            if attempt < args.retries:
                stop.wait(1)
    return False


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--jobs", type=int, default=1, help="concurrent trial networks")
    parser.add_argument("--retries", type=int, default=1, help="extra attempts per failed trial")
    parser.add_argument("--base-port", type=int, default=40000, help="first loopback P2P port")
    parser.add_argument("--force", action="store_true", help="replace completed examples too")
    args = parser.parse_args()
    markets = json.loads(CATALOG.read_text(encoding="utf-8"))
    slugs = [market["id"] for market in markets]
    if len(set(slugs)) != len(slugs) or not all(
            len(slug) <= 48 and re.fullmatch("[a-z0-9]+(-[a-z0-9]+)*", slug) for slug in slugs):
        parser.error("market IDs must be unique slugs")
    if args.jobs < 1 or args.retries < 0:
        parser.error("set --jobs >= 1 and --retries >= 0")
    if args.base_port < 1024 or args.base_port + 128 * (len(markets) - 1) + 109 > 65535:
        parser.error("the selected port range does not fit in 1024..65535")
    stop = threading.Event()
    for signum in (signal.SIGINT, signal.SIGTERM):
        signal.signal(signum, lambda *_: stop.set())
    with ThreadPoolExecutor(max_workers=args.jobs) as pool:
        tasks = {market["id"]: pool.submit(record, index, market, args, stop)
                 for index, market in enumerate(markets)}
        failed = [slug for slug, task in tasks.items() if not task.result()]
    if failed:
        raise SystemExit("Incomplete trials: " + ", ".join(failed))
    print(f"All {len(markets)} markets recorded.", flush=True)


if __name__ == "__main__":
    main()

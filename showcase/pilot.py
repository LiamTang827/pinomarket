"""Run one local ordering pilot and export independently verifiable results."""

import json
from http.client import HTTPConnection, HTTPException
import os
import shutil
import subprocess
import tempfile
import threading
import time
from pathlib import Path
from typing import Callable
from urllib.request import ProxyHandler, build_opener


class IdleTimeout(Exception):
    """The operator never requested an admission window."""


class ValidatorGate:
    """Hold a fresh committee at readiness until the operator starts its one batch."""

    def __init__(self, node):
        self.node = node
        self.proceed = threading.Event()
        self.context = None
        self.port = None

    def wait(self, manifest, first_port, validators, update, stop, timeout=600):
        peer = next(p for p in manifest["peers"] if p["id"] == self.node)
        self.context = manifest["context"]
        self.port = int(first_port) + peer["index"]
        deadline = time.monotonic() + timeout
        update({"stage": "ready", "key": peer["public_key"], "context": self.context,
                "expiresAt": int((time.time() + timeout) * 1000)})
        while not self.proceed.wait(0.25):
            _check_running(stop, validators)
            if time.monotonic() >= deadline:
                raise IdleTimeout()

    def health(self):
        # Never issue a request to a browser-supplied address or follow redirects.
        conn = HTTPConnection("127.0.0.1", self.port, timeout=0.7)
        try:
            conn.request("GET", "/health")
            response = conn.getresponse()
            result = json.loads(response.read(4096))
            if (response.status == 200 and isinstance(result, dict) and result.get("ok") is True
                    and result.get("node") == self.node and result.get("context") == self.context
                    and type(result.get("height")) is int and result["height"] > 0):
                return {"node": self.node, "height": result["height"], "ok": True}
        except (OSError, ValueError, HTTPException):
            pass
        finally:
            conn.close()
        return {"node": self.node, "height": None, "ok": False}


def _stop_processes(processes):
    """Signal the entire set first, then reap every process with a shared grace period."""
    for proc in processes:
        if proc.poll() is None:
            proc.terminate()
    deadline = time.monotonic() + 4
    for proc in processes:
        try:
            proc.wait(timeout=max(0, deadline - time.monotonic()))
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()


def _check_running(stop, validators):
    if stop.is_set():
        raise RuntimeError("The ordering trial was stopped.")
    for name, (proc, log_path) in validators.items():
        if proc.poll() is not None:
            with log_path.open("rb") as log:
                log.seek(max(0, os.fstat(log.fileno()).st_size - 1800))
                detail = log.read().decode(errors="replace").strip()
            raise RuntimeError(f"{name} exited during the ordering trial (code {proc.returncode}). {detail}")


def _network(binary, args, stop, validators, timeout=60):
    """Poll the CLI so shutdown or an early validator exit interrupts the command."""
    _check_running(stop, validators)
    deadline = time.monotonic() + timeout
    proc = subprocess.Popen([binary, "network", *args], stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    try:
        while True:
            _check_running(stop, validators)
            if time.monotonic() >= deadline:
                raise RuntimeError(f"The network {args[0]} command timed out.")
            try:
                stdout, stderr = proc.communicate(timeout=0.25)
                break
            except subprocess.TimeoutExpired:
                continue
        if proc.returncode:
            detail = (stderr.strip() or stdout.strip())[-1800:]
            raise RuntimeError(f"The network {args[0]} command failed. {detail}")
        return stdout
    finally:
        if proc.poll() is None:
            _stop_processes([proc])
        proc.stdout.close()
        proc.stderr.close()


def _wait_for_lock(manifest, packet_id, stop, validators):
    # Read a validator's committed application snapshot. The later offline
    # verification checks that this observed lock agrees with the signed state.
    url = manifest["peers"][0]["api"] + "/state"
    opener = build_opener(ProxyHandler({}))
    deadline = time.monotonic() + 90
    last_error = ""
    while time.monotonic() < deadline:
        _check_running(stop, validators)
        try:
            with opener.open(url, timeout=1) as response:
                state = json.load(response)
        except OSError as error:
            last_error = str(error)
        else:
            if state["context"] != manifest["context"]:
                raise RuntimeError("The validator returned state for a different network.")
            locks = list(state["services"])
            if state["active_service"]:
                locks.append(state["active_service"])
            for lock in locks:
                if packet_id in lock["items"]:
                    return lock, lock["items"].index(packet_id) + 1
        stop.wait(0.2)
    raise RuntimeError(f"No committed lock observed for packet {packet_id}. {last_error}".strip())


def _publish(source, output):
    """Place a completed public file atomically in the artifact directory."""
    with tempfile.NamedTemporaryFile(dir=output.parent, delete=False) as tmp:
        try:
            with source.open("rb") as src:
                shutil.copyfileobj(src, tmp)
            tmp.flush()
            os.replace(tmp.name, output)
        finally:
            Path(tmp.name).unlink(missing_ok=True)


def run_pilot(repo: Path, run_dir: Path, quantity: int, limit: int,
              update: Callable[[dict], None], stop: threading.Event, *,
              listing=None, price=60, nodes=5, alice_first=False, ports=None, gate=None):
    if type(quantity) is not int or not 1 <= quantity <= 10:
        raise ValueError("Quantity must be an integer from 1 to 10.")
    if type(limit) is not int or not 1 <= limit <= 100:
        raise ValueError("Price limit must be an integer from 1 to 100.")
    if type(nodes) is not int or not 4 <= nodes <= 10:
        raise ValueError("A pilot requires 4 to 10 validators.")
    if type(price) is not int or not 1 <= price <= 99:
        raise ValueError("Listing price must be an integer from 1 to 99.")
    base, api = ports or (os.environ.get("PINO_SHOWCASE_BASE_PORT", "36656"),
                          os.environ.get("PINO_SHOWCASE_API_PORT", "38000"))
    listing_args = ["-listing", listing] if listing else []
    market_args = [*listing_args, "-price", str(price)] if listing else []
    binary = repo.resolve() / "bin" / "pinocchio"
    if not os.access(binary, os.X_OK):
        raise RuntimeError("Build bin/pinocchio before starting the ordering trial.")
    run_dir = run_dir.resolve()
    run_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
    public = run_dir / "public-artifacts"
    public.mkdir(mode=0o700)
    validators = {}
    _check_running(stop, validators)
    update({"stage": "starting"})
    with tempfile.TemporaryDirectory(dir=run_dir, prefix=".validator-run-") as tmp:
        workspace = Path(tmp)
        net = workspace / "network"
        identities = [f"node-{i}" for i in range(1, nodes + 1)]
        hosts = ",".join(f"{name}=127.0.0.1" for name in identities)
        _network(binary, ["pilot-init", "-dir", net, "-validators", hosts,
                          "-base-port", str(base), "-api-port", str(api),
                          "-window-blocks", "30", "-block-interval", "300ms",
                          "-ordering", "aion", "-ingress", "software", *market_args], stop, validators)
        _publish(net / "public" / "manifest.json", public / "manifest.json")
        manifest = json.loads((public / "manifest.json").read_text())
        quorum = manifest["policy"]["quorum"]
        receipts = {}
        try:
            for name in identities:
                _check_running(stop, validators)
                folder = net / "validators" / name
                log_path = workspace / (name + ".log")
                with log_path.open("wb") as log:
                    proc = subprocess.Popen([binary, "network", "node", "-config", folder / "node.json"],
                                            stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT)
                validators[name] = (proc, log_path)
            _network(binary, ["ready", "-dir", public, "-timeout", "60s"], stop, validators, timeout=65)
            if gate:
                gate.wait(manifest, api, validators, update, stop)
            opened = json.loads(_network(binary, ["open", "-dir", public], stop, validators))
            update({"stage": "admitting", "round": opened["number"], "quorum": quorum})
            submissions = [("bob", 7, price), ("alice", quantity, limit)]
            if alice_first:
                submissions.reverse()
            for trader, shares, cap in submissions:
                client = net / "clients" / trader
                receipt_path = client / "receipt.json"
                _network(binary, ["submit", "-dir", client, "-owner", trader, "-quantity", str(shares),
                                  "-limit", str(cap), "-nonce", "0", "-out", receipt_path,
                                  *listing_args], stop, validators)
                receipt = json.loads(receipt_path.read_text())
                admission = json.loads(_network(binary, ["verify-receipt", "-dir", public, "-packet", receipt_path],
                                                stop, validators))
                packet = receipt["packet"]
                if (not admission["verified"] or not admission["quorum"] or
                        packet["header"]["owner"] != trader or packet["header"]["round"] != opened["number"]):
                    raise RuntimeError(f"The network did not certify {trader}'s order in this round.")
                receipts[trader] = packet["time_proof"]["claim"]["packet_id"]
                _publish(receipt_path, public / f"{trader}-receipt.json")
                if trader == "alice":
                    update({"stage": "admitted", "promises": admission["promises"], "quorum": quorum,
                            "round": opened["number"], "packet_id": receipts["alice"]})
            lock, position = _wait_for_lock(manifest, receipts["alice"], stop, validators)
            if receipts["bob"] not in lock["items"]:
                raise RuntimeError("The competing orders were not locked in the same batch.")
            update({"stage": "locked", "position": position, "lock_height": lock["height"],
                    "packet_id": receipts["alice"]})
            for trader in receipts:
                _network(binary, ["order-proof", "-dir", public, "-receipt", public / f"{trader}-receipt.json",
                                  "-out", public / f"{trader}-proof.json", "-timeout", "90s"],
                         stop, validators, timeout=95)
        finally:
            _stop_processes([proc for proc, _ in validators.values()])
            validators.clear()

        _check_running(stop, validators)
        update({"stage": "verifying"})
        orders = []
        for trader, packet_id in receipts.items():
            verified = _network(binary, ["verify-order-proof", "-dir", public, "-proof", public / f"{trader}-proof.json",
                                         "-receipt", public / f"{trader}-receipt.json", "-packet-id", packet_id],
                                stop, validators)
            order = json.loads(verified)
            if (not order["verified"] or not order["quorum"] or order["order_ref"] != trader + ":0" or
                    order["network_context"] != manifest["context"] or order["lock_id"] != lock["id"] or
                    order["lock_height"] != lock["height"] or order["position"] != lock["items"].index(packet_id) + 1):
                raise RuntimeError(f"The offline result for {trader} disagrees with the observed trial.")
            result_path = workspace / f"{trader}-result.json"
            result_path.write_text(verified)
            _publish(result_path, public / result_path.name)
            orders.append(order)
    _check_running(stop, validators)
    update({"stage": "verified", "orders": sorted(orders, key=lambda order: order["position"])})

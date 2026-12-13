"""Project one verified market trial into the public order and node views."""
import json
import re
import subprocess
from pathlib import Path


def load_evidence(repo: Path, market: dict, directory=None) -> dict:
    slug, price, nodes = market["id"], market["yes"], market["nodes"]
    if (not isinstance(slug, str) or not re.fullmatch(r"[a-z0-9]+(?:-[a-z0-9]+)*", slug)
            or type(price) is not int or type(nodes) is not int):
        raise ValueError("Invalid market trial configuration")
    directory = Path(directory) if directory is not None else repo / "examples" / "markets" / slug
    path = directory / "alice-proof.json"
    manifest = json.loads((directory / "manifest.json").read_bytes())
    policy = manifest["policy"]
    if (policy.get("listing"), policy.get("price_cents"), policy["nodes"], policy["ordering"]) != (
            slug, price, nodes, "aion"):
        raise ValueError(f"{slug}: manifest does not match the catalog")

    # The Go verifier authenticates the signed snapshot, recomputes its queue,
    # checks decryption and accounting, and binds the receipt to one packet.
    result = subprocess.run(
        [str(repo / "bin" / "pinocchio"), "network", "verify-order-proof",
         "-dir", str(directory), "-proof", str(path)],
        capture_output=True, timeout=30, text=True,
    )
    if result.returncode:
        raise ValueError(f"{slug}: order proof verification failed: {result.stderr.strip()}")
    verified = json.loads(result.stdout)
    proof = json.loads(path.read_bytes())
    snapshot = proof["snapshot"]
    alice = verified["packet_id"]
    if (not verified["verified"] or not verified["quorum"] or verified["order_ref"] != "alice:0"
            or verified["network_context"] != manifest["context"] or snapshot["context"] != manifest["context"]
            or len(snapshot["registrations"]) != 1 or len(snapshot["services"]) != 1):
        raise ValueError(f"{slug}: expected a single verified round with Alice's receipt")
    registration = snapshot["registrations"][0]
    lock = snapshot["services"][0]
    if (lock["id"] != verified["lock_id"] or len(lock["items"]) != 2
            or registration["ordered_ids"] != lock["items"] or len(snapshot["openings"]) != 2):
        raise ValueError(f"{slug}: expected one two-order batch")

    orders = []
    for i, packet in enumerate(lock["items"]):
        opening, trade = snapshot["openings"][i], snapshot["results"][i]
        order = opening["order"]
        if (opening["id"] != packet or order["kind"] != "buy" or order["listing"] != slug
                or order["quantity"] != 7 or order["limit_cents"] != price or trade["filled"] != (7, 3)[i]):
            raise ValueError(f"{slug}: expected two competing bids for ten shares")
        # A packet can have several certificates. Only the registered one sets
        # its position. Keep nanoseconds as decimal strings for JavaScript.
        claim = snapshot["orders"][packet]["time_proof"]["claim"]
        orders.append({"owner": order["owner"], "packet": packet, "timeNs": str(claim["unix_nano"]),
                       "quantity": order["quantity"], "filled": trade["filled"], "cost": trade["cost_cents"]})
    if {order["owner"] for order in orders} != {"alice", "bob"}:
        raise ValueError(f"{slug}: expected Alice and Bob")

    voted = {v["verifier"] for v in snapshot["orders"][alice]["time_proof"]["votes"]}
    promised = {p["node"] for p in proof["receipt"]["promises"]}
    listed = {entry["node"] for entry in registration["selected_lists"]
              if any(p["time_proof"]["claim"]["packet_id"] == alice for p in entry["packets"])}
    shared = {s["index"] for s in lock["shares"][alice]}
    peers = [{"id": p["id"], "key": p["public_key"], "voted": p["id"] in voted,
              "promised": p["id"] in promised, "listed": p["id"] in listed,
              "shared": p["index"] in shared} for p in manifest["peers"]]
    return {
        "market": slug, "price": price, "nodes": nodes, "quorum": policy["quorum"],
        "threshold": policy["threshold"], "ordering": policy["ordering"], "context": manifest["context"],
        "packet": alice, "round": registration["round"], "lockHeight": lock["height"],
        "lockId": lock["id"], "orders": orders, "peers": peers,
    }

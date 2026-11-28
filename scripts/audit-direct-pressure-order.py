#!/usr/bin/env python3
"""Compare the archived certified order with each node's local candidate trace."""

import argparse
import gzip
import json
from collections import defaultdict
from pathlib import Path


def read_json(path):
    with path.open() as stream:
        return json.load(stream)


def certificate_key(certificate, packet_id, faults):
    observations = {}
    for promise in certificate["promises"]:
        if promise["id"] != packet_id:
            raise ValueError(f"Promise refers to a different packet than {packet_id}")
        for record in promise["direct_observations"]:
            if record["id"] != packet_id:
                raise ValueError(f"Observation refers to a different packet than {packet_id}")
            node, stamp = record["node"], record["received_unix_nano"]
            observations[node] = min(observations.get(node, stamp), stamp)
    return sorted(observations.values())[faults], packet_id


def read_candidates(directory):
    candidates = defaultdict(list)
    for path in sorted(directory.glob("node-*.jsonl")):
        with path.open() as stream:
            for line in stream:
                event = json.loads(line)
                if event["event"] == "candidate_submitted":
                    candidates[event["batch"]].append(event)
    return candidates


def earliest_comparison(candidates, locked, orders):
    earliest = min(event["unix_nano"] for event in candidates)
    tied = [event for event in candidates if event["unix_nano"] == earliest]
    sequences = {tuple(event["order_ids"]) for event in tied}
    same_sequence = None
    if len(sequences) == 1:
        same_sequence = next(iter(sequences)) == tuple(locked)
    return {
        "earliest_attempt_nodes": sorted({event["node"] for event in tied}),
        "earliest_attempt_order_sequences": [
            [orders[pid]["order_id"] for pid in sequence] for sequence in sorted(sequences)
        ],
        "matches_locked_sequence": same_sequence,
    }


def audit_run(directory):
    orders = {row["packet_id"]: row for row in read_json(directory / "orders.json")}
    faults = read_json(directory / "manifest.json")["policy"]["faults"]
    candidates = read_candidates(directory)
    with gzip.open(directory / "evidence.json.gz", "rt") as stream:
        state = json.load(stream)
    locks = list(state["services"])
    if state["active_service"]:
        locks.append(state["active_service"])
    if len(locks) != len(state["registrations"]):
        raise ValueError(f"{directory}: registration/lock count differs")

    batches = []
    boundaries = []
    previous = None
    for registration, lock in zip(state["registrations"], locks):
        number = lock["number"]
        ids = lock["items"]
        certs = registration["direct_certificates"]
        if ids != registration["ordered_ids"] or len(certs) != len(ids) or not ids:
            raise ValueError(f"{directory}, batch {number}: incomplete lock or registration")
        keys = [certificate_key(cert, pid, faults) for cert, pid in zip(certs, ids)]
        for position, (score, pid) in enumerate(keys, 1):
            row = orders[pid]
            if row["certified_score_unix_nano"] != score:
                raise ValueError(f"{directory}, {pid}: score disagrees with orders.json")
            if row.get("batch") and (row["batch"], row["position"]) != (number, position):
                raise ValueError(f"{directory}, {pid}: position disagrees with orders.json")
        ordered = all(a < b for a, b in zip(keys, keys[1:]))
        batches.append({
            "batch": number,
            "strictly_sorted": ordered,
            "locked_orders": [orders[pid]["order_id"] for pid in ids],
            **earliest_comparison(candidates[number], ids, orders),
        })
        if previous:
            last_number, last_key = previous
            first_key = keys[0]
            boundaries.append({
                "previous_batch": last_number,
                "next_batch": number,
                "previous_last_order": orders[last_key[1]]["order_id"],
                "next_first_order": orders[first_key[1]]["order_id"],
                "previous_last_score_minus_next_first_ms": (last_key[0] - first_key[0]) / 1e6,
                "reversed": last_key > first_key,
            })
        previous = number, keys[-1]
    return {
        "run": directory.name,
        "batches": batches,
        "boundaries": boundaries,
        "sorted_batches": sum(batch["strictly_sorted"] for batch in batches),
        "reversed_boundaries": sum(boundary["reversed"] for boundary in boundaries),
        "earliest_sequence_matches": sum(batch["matches_locked_sequence"] is True for batch in batches),
        "earliest_sequence_ties_unresolved": sum(batch["matches_locked_sequence"] is None for batch in batches),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path, help="Series directory containing finished run subdirectories")
    args = parser.parse_args()
    paths = sorted(args.directory.glob("*/summary.json"))
    if not paths:
        parser.error("No finished run directories found")
    print(json.dumps({"schema": 1, "runs": [audit_run(path.parent) for path in paths]}, indent=2))


if __name__ == "__main__":
    main()

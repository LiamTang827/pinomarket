"""Check the signed market examples after building bin/pinocchio."""
import json
import shutil
import tempfile
import unittest
from pathlib import Path

from evidence import load_evidence


REPO = Path(__file__).resolve().parents[1]
CATALOG = json.loads((REPO / "showcase/web/markets.json").read_bytes())
ARCHIVES = REPO / "examples/markets"


class EvidenceTest(unittest.TestCase):
    def test_every_market_has_independent_signed_evidence(self):
        contexts = set()
        for market in CATALOG:
            with self.subTest(market=market["id"]):
                evidence = load_evidence(REPO, market)
                self.assertNotIn(evidence["context"], contexts)
                contexts.add(evidence["context"])
                self.assertEqual(evidence["market"], market["id"])
                self.assertEqual(evidence["price"], market["yes"])
                self.assertEqual(evidence["ordering"], "aion")
                self.assertEqual(len(evidence["peers"]), market["nodes"])
                self.assertEqual(sum(p["voted"] for p in evidence["peers"]), evidence["quorum"])
                self.assertGreaterEqual(sum(p["promised"] for p in evidence["peers"]), evidence["quorum"])
                self.assertGreaterEqual(sum(p["shared"] for p in evidence["peers"]), evidence["threshold"])
                proof = json.loads((ARCHIVES / market["id"] / "alice-proof.json").read_bytes())
                snapshot = proof["snapshot"]
                lock = snapshot["services"][0]
                self.assertEqual(evidence["lockId"], lock["id"])
                self.assertEqual([o["packet"] for o in evidence["orders"]], lock["items"])
                self.assertEqual([o["filled"] for o in evidence["orders"]], [7, 3])
                self.assertEqual(sum(o["cost"] for o in evidence["orders"]), market["yes"] * 10)
                priorities = [(int(o["timeNs"]), o["packet"]) for o in evidence["orders"]]
                self.assertEqual(priorities, sorted(priorities))
                for order in evidence["orders"]:
                    claim = snapshot["orders"][order["packet"]]["time_proof"]["claim"]
                    self.assertEqual(order["timeNs"], str(claim["unix_nano"]))
                    self.assertEqual(order["owner"] == "alice", order["packet"] == evidence["packet"])
                indices = {share["index"] for share in lock["shares"][evidence["packet"]]}
                self.assertEqual({i for i, p in enumerate(evidence["peers"]) if p["shared"]}, indices)
                selected = snapshot["registrations"][0]["selected_lists"]
                listed = {entry["node"] for entry in selected if any(
                    p["header"]["owner"] == "alice" for p in entry["packets"])}
                self.assertEqual({p["id"] for p in evidence["peers"] if p["listed"]}, listed)

    def test_reject_wrong_catalog_or_market(self):
        market = CATALOG[0]
        directory = ARCHIVES / market["id"]
        for change in ({"id": "wrong-market"}, {"id": "../market"},
                       {"yes": market["yes"] + 1}, {"nodes": market["nodes"] + 1}):
            with self.subTest(change=change), self.assertRaises(ValueError):
                load_evidence(REPO, {**market, **change}, directory)

    def test_reject_tampered_signed_state(self):
        market = CATALOG[0]
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            source = ARCHIVES / market["id"]
            shutil.copyfile(source / "manifest.json", directory / "manifest.json")
            proof = json.loads((source / "alice-proof.json").read_bytes())
            proof["snapshot"]["results"][0]["cost_cents"] += 1
            (directory / "alice-proof.json").write_text(json.dumps(proof))
            with self.assertRaisesRegex(ValueError, "verification failed"):
                load_evidence(REPO, market, directory)


if __name__ == "__main__":
    unittest.main()

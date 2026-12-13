"""Local validator controller, history, evidence and process cleanup."""
import json
from pathlib import Path
import shutil
import tempfile
import threading
import time
import unittest
from urllib.error import HTTPError
from urllib.request import Request

from pilot import IdleTimeout, ValidatorGate
from test_server import HTTP, REPO, request, running_server


START = "/api/validators/start"
RUN = "/api/validators/run"
STOP = "/api/validators/stop"
STATUS = "/api/validators"
INDEX = "/api/market-runs.json"
CONFIG = {"market": "brazil", "node": "node-3"}


def wait_for(base, run_id, stage, timeout=120):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        code, state = request(base, "/api/runs/" + run_id)
        if code != 200 or state["stage"] in (stage, "verified", "stopped", "failed"):
            if code == 200 and state["stage"] == stage:
                return state
            raise AssertionError(f"Expected {stage}, got {state}")
        time.sleep(.4)
    raise AssertionError(f"Did not reach {stage}")


class OperatorTest(unittest.TestCase):
    def test_invalid_controls_origins_and_old_runs(self):
        with tempfile.TemporaryDirectory() as tmp:
            # Simulate a pre-controller market rerun with no operator or start time.
            path = Path(tmp) / ("b" * 32)
            source = REPO / "examples/markets/brazil"
            shutil.copytree(source, path / "public-artifacts")
            proof = json.loads((source / "alice-proof.json").read_bytes())
            manifest = json.loads((source / "manifest.json").read_bytes())
            state = {"id": path.name, "stage": "verified", "market": "brazil", "nodes": 5,
                     "limit": 24, "artifacts": {}, "evidence": {"context": manifest["context"]},
                     "packet_id": proof["receipt"]["packet"]["time_proof"]["claim"]["packet_id"]}
            (path / "state.json").write_text(json.dumps(state))
            stale = Path(tmp) / ("a" * 32)
            stale.mkdir()
            (stale / "state.json").write_text(json.dumps({
                "id": stale.name, "market": "removed", "node": "node-1", "stage": "failed"
            }))
            with running_server(tmp) as base:
                self.assertEqual(request(base, STATUS), (200, {"active": None, "history": []}))
                records = request(base, INDEX)[1]
                self.assertEqual([record["id"] for record in records], [path.name])
                self.assertEqual(records[0]["evidence"]["packet"], state["packet_id"])
                self.assertGreater(records[0]["startedAt"], 0)
                (path / "public-artifacts/alice-proof.json").write_text("{}")
                self.assertEqual(request(base, INDEX), (200, []))
                for bad in ({"node": []}, {"node": "node-6"}, {"market": "../other"},
                            {"market": False}, {"config": "node.json"}):
                    self.assertEqual(request(base, START, {**CONFIG, **bad})[0], 400)
                for action in (RUN, STOP):
                    self.assertEqual(request(base, action, {"id": "../wrong"})[0], 400)
                    self.assertEqual(request(base, action, {"id": path.name})[0], 409)
                for api, body in [(STATUS, None), (INDEX, None), (START, json.dumps(CONFIG).encode())]:
                    req = Request(base + api, data=body, headers={"Content-Type": "application/json",
                                                               "Origin": "https://example.org"})
                    with self.assertRaises(HTTPError) as denied:
                        HTTP.open(req, timeout=10)
                    self.assertEqual(denied.exception.code, 403)
                    denied.exception.close()

    def test_real_session_and_shutdown(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            with running_server(root) as base:
                code, started = request(base, START, CONFIG)
                self.assertEqual(code, 202)
                run_id = started["id"]
                control = {"id": run_id}
                self.assertEqual(request(base, START, CONFIG)[0], 409)
                self.assertEqual(request(base, "/api/runs", {"quantity": 7, "limit": 60})[0], 409)
                ready = wait_for(base, run_id, "ready")
                self.assertEqual(ready["health"]["node"], CONFIG["node"])
                self.assertTrue(ready["health"]["ok"])
                self.assertGreater(ready["health"]["height"], 0)
                self.assertGreater(ready["expiresAt"], ready["startedAt"])
                active = request(base, STATUS)[1]["active"]
                self.assertEqual(active["id"], run_id)
                self.assertEqual(active["stage"], "ready")
                self.assertEqual(request(base, RUN, control)[1]["stage"], "admitting")
                self.assertEqual(request(base, RUN, control)[0], 409)
                finished = wait_for(base, run_id, "verified")
                self.assertIsNone(finished["health"])
                self.assertEqual(finished["evidence"]["context"], ready["context"])
                self.assertEqual(finished["evidence"]["peers"][2]["key"], ready["key"])
                self.assertEqual(request(base, INDEX)[1], [finished])
                self.assertEqual(request(base, STATUS)[1], {"active": None, "history": [finished]})
                self.assertEqual(request(base, finished["artifacts"]["proof"])[0], 200)
                self.assertEqual(request(base, f"/api/runs/{run_id}/artifacts/node.json")[0], 404)
                self.assertEqual(request(base, "/api/portfolio")[1]["trades"], [])
                self.assertFalse(list((root / run_id).glob(".validator-run-*")))

                # A stale stop must never apply to a newer session.
                second = request(base, START, CONFIG)[1]["id"]
                self.assertEqual(request(base, STOP, control)[0], 409)
                self.assertEqual(request(base, STOP, {"id": second})[0], 202)
                wait_for(base, second, "stopped", timeout=15)
                third = request(base, START, CONFIG)[1]["id"]
                wait_for(base, third, "ready")

            self.assertFalse(list(root.glob("*/.validator-run-*")))
            with running_server(root) as base:
                history = request(base, STATUS)[1]
                self.assertIsNone(history["active"])
                self.assertEqual([r["stage"] for r in history["history"]], ["failed", "stopped", "verified"])
                self.assertEqual(request(base, INDEX)[1], [finished])
                (root / run_id / "public-artifacts/manifest.json").unlink()
                self.assertEqual(request(base, INDEX)[1], [])
                self.assertEqual(request(base, STATUS)[1]["history"][-1]["stage"], "failed")

    def test_idle_timeout(self):
        gate = ValidatorGate("node-2")
        manifest = {"context": "test", "peers": [{"id": "node-2", "index": 1, "public_key": "key"}]}
        with self.assertRaises(IdleTimeout):
            gate.wait(manifest, 33000, {}, lambda _: None, threading.Event(), timeout=0)


if __name__ == "__main__":
    unittest.main()

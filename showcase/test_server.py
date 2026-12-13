"""Exercise the browser API against real validators. Build bin/pinocchio first."""
import json
import subprocess
import sys
import tempfile
import time
import unittest
import uuid
from contextlib import contextmanager
from pathlib import Path
from urllib.error import HTTPError
from urllib.request import ProxyHandler, Request, build_opener

REPO = Path(__file__).resolve().parents[1]
HTTP = build_opener(ProxyHandler({}))


@contextmanager
def running_server(directory):
    proc = subprocess.Popen(
        [sys.executable, str(REPO / "showcase/server.py"), "--port", "0",
         "--data-dir", str(directory)],
        cwd=REPO, stdout=subprocess.PIPE, text=True,
    )
    try:
        banner = proc.stdout.readline().strip()
        if not banner.startswith("Pinomarket    http://127.0.0.1:"):
            raise AssertionError(f"Showcase failed to start: {banner}")
        yield banner.split()[-1]
    finally:
        if proc.poll() is None:
            proc.terminate()
        try:
            proc.wait(timeout=15)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
            raise
        finally:
            proc.stdout.close()


def request(base, path, body=None):
    data = None if body is None else json.dumps(body).encode()
    req = Request(base + path, data=data, headers={"Content-Type": "application/json"})
    try:
        with HTTP.open(req, timeout=10) as response:
            return response.status, json.load(response)
    except HTTPError as error:
        with error:
            return error.code, json.load(error)


class ShowcaseTest(unittest.TestCase):
    def test_market_archive_and_trial(self):
        with tempfile.TemporaryDirectory() as tmp, running_server(tmp) as base:
            status, archive = request(base, "/api/market-evidence.json")
            self.assertEqual(status, 200)
            market = archive["bitcoin"]
            self.assertEqual((market["nodes"], market["quorum"], market["threshold"]), (7, 5, 4))
            folder = "/artifacts/markets/bitcoin/"
            self.assertEqual(request(base, folder + "manifest.json")[1]["context"], market["context"])
            self.assertEqual(request(base, folder + "alice-proof.json")[1]["snapshot"]["context"], market["context"])
            self.assertEqual(request(base, folder + "node.json")[0], 404)
            args = {"market": "bitcoin", "first": "alice"}
            for change in ({"first": "mallory"}, {"market": []}, {"market": "../unknown"}, {"price": 1}):
                self.assertEqual(request(base, "/api/market-trials", {**args, **change})[0], 400)
            status, state = request(base, "/api/market-trials", args)
            self.assertEqual(status, 202)
            deadline = time.monotonic() + 180
            while state["stage"] not in ("failed", "verified") and time.monotonic() < deadline:
                time.sleep(1)
                status, state = request(base, "/api/runs/" + state["id"])
                self.assertEqual(status, 200)
            self.assertEqual(state["stage"], "verified", state.get("error"))
            new = state["evidence"]
            self.assertNotEqual(new["context"], market["context"])
            self.assertEqual((new["market"], new["price"], new["nodes"]), ("bitcoin", market["price"], 7))
            self.assertEqual([o["filled"] for o in new["orders"]], [7, 3])
            self.assertEqual(request(base, "/api/portfolio")[1]["trades"], [])
            self.assertEqual(request(base, "/api/market-evidence.json")[1]["bitcoin"], market)

    def test_paper_account_over_http(self):
        order = {"market": "brazil", "side": "yes", "quantity": 10, "action": "buy",
                 "request_id": str(uuid.uuid4())}
        with tempfile.TemporaryDirectory() as tmp:
            with running_server(tmp) as base:
                self.assertEqual(request(base, "/api/portfolio"), (200, {"cash": 100000, "trades": []}))
                external = Request(base + "/api/trades", data=json.dumps(order).encode(),
                                   headers={"Origin": "https://example.org", "Content-Type": "application/json"})
                with self.assertRaises(HTTPError) as denied:
                    HTTP.open(external, timeout=10)
                self.assertEqual(denied.exception.code, 403)
                denied.exception.close()
                self.assertEqual(request(base, "/api/trades", {**order, "price": 1})[0], 400)
                status, bought = request(base, "/api/trades", order)
                self.assertEqual((status, bought["cash"], len(bought["trades"])), (200, 99760, 1))
                self.assertEqual(request(base, "/api/trades", order), (200, bought))
            with running_server(tmp) as base:
                self.assertEqual(request(base, "/api/portfolio"), (200, bought))
                sale = {**order, "action": "sell", "request_id": str(uuid.uuid4())}
                status, sold = request(base, "/api/trades", sale)
                self.assertEqual((status, sold["cash"], len(sold["trades"])), (200, 100000, 2))
                self.assertEqual(request(base, "/api/trades", {**sale, "request_id": str(uuid.uuid4())})[0], 400)

    def test_trial_and_persisted_receipt(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            with running_server(directory) as base:
                status, example = request(base, "/api/example")
                self.assertEqual(status, 200)
                self.assertEqual(example["orders"][0]["result"]["filled"], 3)
                self.assertEqual(request(base, "/api/runs", {"quantity": True, "limit": 60})[0], 400)
                status, run = request(base, "/api/runs", {"quantity": 5, "limit": 59})
                self.assertEqual(status, 202)
                run_path = "/api/runs/" + run["id"]
                status, busy = request(base, "/api/runs", {"quantity": 1, "limit": 60})
                self.assertEqual((status, busy["run_id"]), (409, run["id"]))
                deadline = time.monotonic() + 180
                while run["stage"] not in ("verified", "failed") and time.monotonic() < deadline:
                    time.sleep(0.5)
                    status, run = request(base, run_path)
                    self.assertEqual(status, 200)
                self.assertEqual(run["stage"], "verified", run)
                orders = {order["order_ref"]: order for order in run["orders"]}
                alice, bob = orders["alice:0"], orders["bob:0"]
                self.assertTrue(alice["verified"] and bob["verified"])
                self.assertEqual(alice["lock_id"], bob["lock_id"])
                self.assertEqual({alice["position"], bob["position"]}, {1, 2})
                self.assertEqual(alice["result"]["status"], "limit_not_met")
                self.assertEqual(alice["result"]["filled"], 0)
                self.assertEqual(bob["result"]["filled"], 7)
                self.assertFalse(list((directory / run["id"]).glob(".validator-run-*")))

            # A new process can serve the completed run and its public artifacts.
            with running_server(directory) as base:
                self.assertEqual(request(base, run_path)[1], run)
                self.assertEqual(request(base, run_path + "/artifacts/node.json")[0], 404)
                downloads = directory / "observer"
                downloads.mkdir()
                for url in run["artifacts"].values():
                    with HTTP.open(base + url, timeout=10) as response:
                        (downloads / url.rsplit("/", 1)[1]).write_bytes(response.read())
            verified = subprocess.check_output([
                str(REPO / "bin/pinocchio"), "network", "verify-order-proof",
                "-dir", str(downloads), "-proof", str(downloads / "alice-proof.json"),
                "-receipt", str(downloads / "alice-receipt.json"),
                "-packet-id", alice["packet_id"],
            ])
            self.assertEqual(json.loads(verified), alice)


if __name__ == "__main__":
    unittest.main()

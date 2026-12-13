"""Local HTTP API for the Pinomarket paper account and ordering pilot."""
import argparse
import fcntl
import json
import os
from pathlib import Path
import re
import signal
import sqlite3
import subprocess
import sys
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit

from evidence import load_evidence
from market import MarketLedger, TradeError
from pilot import run_pilot


REPO = Path(__file__).resolve().parents[1]
EXAMPLE = REPO / "examples" / "ordering-pilot"
EXAMPLE_PACKET = "33dc83c1606b7fda48ac676fc4d928089b20bc698883a7560143523259ea9819"
RUN_PATH = re.compile(r"/api/runs/([0-9a-f]{32})(?:/artifacts/([a-z-]+\.json))?")
PUBLIC_FILES = {"proof": "alice-proof.json", "manifest": "manifest.json",
                "receipt": "alice-receipt.json"}
WEB = REPO / "showcase" / "web"
STATIC = {
    "/": (WEB / "index.html", "text/html; charset=utf-8"),
    "/index.html": (WEB / "index.html", "text/html; charset=utf-8"),
    "/verify.html": (WEB / "verify.html", "text/html; charset=utf-8"),
    "/markets.json": (WEB / "markets.json", "application/json; charset=utf-8"),
    "/market.js": (WEB / "market.js", "text/javascript; charset=utf-8"),
    "/market.css": (WEB / "market.css", "text/css; charset=utf-8"),
    "/ordering.js": (WEB / "ordering.js", "text/javascript; charset=utf-8"),
    "/ordering.css": (WEB / "ordering.css", "text/css; charset=utf-8"),
    "/app.js": (WEB / "app.js", "text/javascript; charset=utf-8"),
    "/styles.css": (WEB / "styles.css", "text/css; charset=utf-8"),
    "/assets/logo.png": (REPO / "docs/assets/pinomarket-logo.png", "image/png"),
    "/assets/hero.jpg": (WEB / "assets/hero.jpg", "image/jpeg"),
    "/assets/tiles.jpg": (WEB / "assets/tiles.jpg", "image/jpeg"),
    "/whitepaper.pdf": (REPO / "docs/whitepaper/Pinomarket-v0.1.zh-CN.pdf", "application/pdf"),
}


def verify_example(directory, packet_id, quantity, limit):
    verified = subprocess.run(
        [str(REPO / "bin/pinocchio"), "network", "verify-order-proof",
         "-dir", str(directory), "-proof", str(directory / PUBLIC_FILES["proof"]),
         "-packet-id", packet_id],
        check=True, capture_output=True, timeout=30, text=True,
    )
    order = json.loads(verified.stdout)
    manifest = json.loads((directory / PUBLIC_FILES["manifest"]).read_bytes())
    proof = json.loads((directory / PUBLIC_FILES["proof"]).read_bytes())
    if not order["verified"] or order["network_context"] != manifest["context"]:
        raise ValueError("公开样本与创世清单不一致")
    opening = next(entry["order"] for entry in proof["snapshot"]["openings"] if entry["id"] == packet_id)
    if (opening["owner"], opening["quantity"], opening["limit_cents"]) != ("alice", quantity, limit):
        raise ValueError("样本说明与已验证的订单内容不一致")
    return {
        "mode": "example", "stage": "verified", "quantity": quantity, "limit": limit,
        "round": proof["receipt"]["packet"]["header"]["round"],
        "orders": [order], "position": order["position"], "packet_id": order["packet_id"],
        "lock_height": order["lock_height"], "promises": order["promises"],
        "quorum": manifest["policy"]["quorum"],
        "artifacts": {name: "/api/example/artifacts/" + PUBLIC_FILES[name]
                      for name in ("proof", "manifest")},
    }


def load_example():
    return verify_example(EXAMPLE, EXAMPLE_PACKET, 7, 60)


def market_archive():
    """Verify each recorded market before exposing its summary or downloads."""
    trials, files = {}, {}
    for market in json.loads((WEB / "markets.json").read_bytes()):
        slug = market["id"]
        if slug in trials or not re.fullmatch("[a-z0-9-]{1,48}", slug):
            raise ValueError("Invalid or duplicate market identifier")
        trials[slug] = load_evidence(REPO, market)
        for filename in ("manifest.json", "alice-proof.json"):
            files[f"/artifacts/markets/{slug}/{filename}"] = REPO / "examples/markets" / slug / filename
    return trials, files


def save_state(directory, state):
    path = directory / "state.tmp"
    path.write_text(json.dumps(state, ensure_ascii=False), encoding="utf-8")
    path.replace(directory / "state.json")


class Busy(Exception):
    def __init__(self, run_id):
        self.run_id = run_id


class Runs:
    def __init__(self, directory):
        self.directory = directory
        self.lock = threading.Lock()
        self.stop = threading.Event()
        self.thread = None
        self.active = None
        directory.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.directory_lock = (directory / ".server.lock").open("a")
        try:
            fcntl.flock(self.directory_lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            self.directory_lock.close()
            raise RuntimeError("已有展示服务正在使用这个数据目录。") from None

    def get(self, run_id):
        path = self.directory / run_id / "state.json"
        if not path.is_file():
            return None
        with self.lock:
            state = json.loads(path.read_bytes())
            if run_id != self.active and state["stage"] not in ("verified", "failed"):
                state.update(stage="failed", error="这轮试验在服务重启前中断。可以提交一轮新的试验。")
                save_state(path.parent, state)
        return state

    def start(self, quantity, limit, market=None, first=None):
        with self.lock:
            if self.stop.is_set():
                raise RuntimeError("服务正在关闭。")
            if self.active:
                raise Busy(self.active)
            run_id = uuid.uuid4().hex
            path = self.directory / run_id
            path.mkdir(mode=0o700)
            state = dict(id=run_id, mode="live", stage="starting", quantity=quantity,
                         limit=limit, artifacts={})
            if market:
                state.update(market=market["market"], first=first, nodes=market["nodes"])
            save_state(path, state)
            self.active = run_id
            self.thread = threading.Thread(
                target=self.execute, args=(path, state.copy()), name="ordering-pilot")
            self.thread.start()
            return state

    def execute(self, path, state):
        config = {}
        if "market" in state:
            config = dict(listing=state["market"], price=state["limit"], nodes=state["nodes"],
                          alice_first=state["first"] == "alice")

        def update(fields):
            if fields["stage"] == "verified" and config:
                trial = dict(id=state["market"], yes=state["limit"], nodes=state["nodes"])
                fields["evidence"] = load_evidence(REPO, trial, path / "public-artifacts")
            with self.lock:
                state.update(fields)
                state["artifacts"] = {
                    key: f"/api/runs/{path.name}/artifacts/{filename}"
                    for key, filename in PUBLIC_FILES.items()
                    if (path / "public-artifacts" / filename).is_file()
                    and (key != "proof" or state["stage"] == "verified")
                }
                save_state(path, state)

        try:
            run_pilot(REPO, path, state["quantity"], state["limit"], update, self.stop, **config)
            if state["stage"] != "verified":
                raise RuntimeError("试验结束时还未取得可验证的订单证明。")
        except Exception as error:
            print(f"Pilot {path.name}: {error}", file=sys.stderr, flush=True)
            update({"stage": "failed", "error": "这轮试验未能完成。请查看展示服务终端中的原因，然后重试。"})
        finally:
            with self.lock:
                self.active = None

    def close(self):
        self.stop.set()
        with self.lock:
            worker = self.thread
        if worker:
            worker.join()
        self.directory_lock.close()


class Handler(BaseHTTPRequestHandler):
    server_version = "Pinomarket"
    sys_version = ""
    timeout = 10

    def send(self, status, content, media_type, filename=None):
        self.send_response(status)
        self.send_header("Content-Type", media_type)
        self.send_header("Content-Length", str(len(content)))
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("Referrer-Policy", "no-referrer")
        self.send_header("Content-Security-Policy",
                         "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; "
                         "connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
        if filename:
            self.send_header("Content-Disposition", f'attachment; filename="{filename}"')
        self.end_headers()
        if self.command != "HEAD":
            try:
                self.wfile.write(content)
            except (BrokenPipeError, ConnectionResetError):
                pass

    def json(self, status, value):
        self.send(status, json.dumps(value, ensure_ascii=False).encode("utf-8"),
                  "application/json; charset=utf-8")

    def send_file(self, path, media_type, filename=None):
        try:
            data = path.read_bytes()
        except FileNotFoundError:
            return self.json(404, {"error": "文件尚不可用。"})
        self.send(200, data, media_type, filename)

    def do_HEAD(self):
        self.do_GET()

    def local_origin(self):
        host = self.headers.get("Host")
        port = self.server.server_port
        local_hosts = {f"127.0.0.1:{port}", f"localhost:{port}"}
        if port == 80:
            local_hosts.update(("127.0.0.1", "localhost"))
        origin = self.headers.get("Origin")
        return host in local_hosts and (origin is None or origin == "http://" + host)

    def do_GET(self):
        path = urlsplit(self.path).path
        if path in STATIC:
            return self.send_file(*STATIC[path])
        if path == "/api/market-evidence.json":
            return self.json(200, self.server.trials)
        if path in self.server.trial_files:
            source = self.server.trial_files[path]
            return self.send_file(source, "application/json", source.name)
        if path == "/api/portfolio":
            if not self.local_origin():
                return self.json(403, {"error": "请从本地 Pinomarket 页面访问模拟账户。"})
            try:
                portfolio = self.server.market.get()
            except sqlite3.Error:
                return self.json(503, {"error": "暂时无法读取模拟账户，请稍后重试。"})
            return self.json(200, portfolio)
        if path == "/api/example":
            return self.json(200, self.server.example)
        if path.startswith("/api/example/artifacts/"):
            for url in self.server.example["artifacts"].values():
                if path == url:
                    name = path.rsplit("/", 1)[1]
                    return self.send_file(EXAMPLE / name, "application/json", name)
        match = RUN_PATH.fullmatch(path)
        if match:
            run_id, filename = match.groups()
            state = self.server.runs.get(run_id)
            if state and filename is None:
                return self.json(200, state)
            if state and path in state["artifacts"].values():
                location = self.server.runs.directory / run_id / "public-artifacts" / filename
                return self.send_file(location, "application/json", filename)
        self.json(404, {"error": "找不到这个页面或试验记录。"})

    def do_POST(self):
        if self.path not in ("/api/runs", "/api/trades", "/api/market-trials"):
            return self.json(404, {"error": "找不到这个接口。"})
        if not self.local_origin():
            return self.json(403, {"error": "请从本地 Pinomarket 页面提交订单。"})
        if self.headers.get_content_type() != "application/json":
            return self.json(415, {"error": "订单须以 JSON 提交。"})
        try:
            size = int(self.headers.get("Content-Length", "0"))
            if not 0 < size <= 1024:
                raise ValueError()
            order = json.loads(self.rfile.read(size))
        except (ValueError, UnicodeError, RecursionError):
            return self.json(400, {"error": "请提交有效的 JSON 订单。"})
        if self.path == "/api/trades":
            try:
                result = self.server.market.trade(order)
            except TradeError as error:
                return self.json(error.status, {"error": str(error)})
            except sqlite3.Error:
                return self.json(503, {"error": "模拟账户暂时不可用，请用同一请求编号重试。"})
            return self.json(200, result)
        trial = None
        first = None
        if self.path == "/api/market-trials":
            if (not isinstance(order, dict) or set(order) != {"market", "first"}
                    or not isinstance(order["market"], str) or order["market"] not in self.server.trials
                    or order["first"] not in ("alice", "bob")):
                return self.json(400, {"error": "请选择已有市场和先提交的测试账户。"})
            trial = self.server.trials[order["market"]]
            first = order["first"]
            order = {"quantity": 7, "limit": trial["price"]}
        try:
            if not isinstance(order, dict) or set(order) != {"quantity", "limit"}:
                raise ValueError()
            quantity, limit = order["quantity"], order["limit"]
            if not (type(quantity) is int and 1 <= quantity <= 10
                    and type(limit) is int and 1 <= limit <= 100):
                raise ValueError()
        except (ValueError, UnicodeError, RecursionError):
            return self.json(400, {"error": "数量须为 1 至 10 的整数，限价须为 1 至 100 个模拟分币的整数。"})
        try:
            state = self.server.runs.start(quantity, limit, trial, first)
        except Busy as error:
            return self.json(409, {"error": "已有试验正在运行，请等它结束后再提交。", "run_id": error.run_id})
        except RuntimeError as error:
            return self.json(503, {"error": str(error)})
        self.json(202, state)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, default=8787)
    parser.add_argument("--data-dir", type=Path, default=REPO / "runs/showcase")
    args = parser.parse_args()
    os.umask(0o077)
    example = load_example()
    with ThreadingHTTPServer(("127.0.0.1", args.port), Handler) as server:
        server.example = example
        server.trials, server.trial_files = market_archive()
        server.runs = Runs(args.data_dir.resolve())
        def stop_server(signum, frame):
            server.runs.stop.set()
            threading.Thread(target=server.shutdown, daemon=True).start()
        for signum in (signal.SIGINT, signal.SIGTERM):
            signal.signal(signum, stop_server)
        try:
            server.market = MarketLedger(server.runs.directory / "paper-account.sqlite3", WEB / "markets.json")
            print(f"Pinomarket    http://127.0.0.1:{server.server_port}", flush=True)
            server.serve_forever()
        finally:
            server.runs.close()


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        sys.exit(f"Pinomarket: {error}")

"""Local HTTP API for the Pinomarket paper account and ordering pilot."""
import argparse
import fcntl
from functools import lru_cache
import json
import os
from pathlib import Path
import re
import signal
import sqlite3
import subprocess
import sys
import threading
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit

from evidence import load_evidence
from market import MarketLedger, TradeError
from pilot import IdleTimeout, ValidatorGate, run_pilot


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
    "/validators.html": (WEB / "validators.html", "text/html; charset=utf-8"),
    "/explorer.html": (WEB / "explorer.html", "text/html; charset=utf-8"),
    **{f"/{name}.css": (WEB / f"{name}.css", "text/css; charset=utf-8")
       for name in ("network", "explorer", "validators")},
    **{f"/{name}.js": (WEB / f"{name}.js", "text/javascript; charset=utf-8")
       for name in ("network", "explorer", "validators", "receipt")},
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


TERMINAL = ("verified", "stopped", "failed")


@lru_cache(maxsize=512)
def verified_market(directory, slug, price, nodes, revision):
    # A fresh process re-verifies old artifacts. Repeated dashboard polls may
    # reuse the result until either public file changes on disk.
    return load_evidence(REPO, dict(id=slug, yes=price, nodes=nodes), directory)


def check_record(directory, state, trial):
    public = directory / "public-artifacts"
    if public.is_symlink():
        raise ValueError("Unexpected artifact directory")
    revision = []
    for name in ("manifest.json", "alice-proof.json"):
        file = public / name
        if file.is_symlink() or not file.is_file():
            raise ValueError("Missing artifact")
        info = file.stat()
        revision.append((info.st_ino, info.st_size, info.st_mtime_ns, info.st_ctime_ns))
    verified = verified_market(public, trial["market"], trial["price"], trial["nodes"], tuple(revision))
    if (verified["packet"] != state.get("packet_id") or verified["context"] != state["evidence"]["context"]
            or verified["context"] != state.get("context", verified["context"])
            or state["nodes"] != verified["nodes"] or state["limit"] != verified["price"]):
        raise ValueError("Recorded trial does not match its public proof")
    if "node" in state and not any(p["id"] == state["node"] and p["key"] == state.get("key")
                                   for p in verified["peers"]):
        raise ValueError("Validator identity does not match its network")
    state["evidence"] = verified


class Runs:
    def __init__(self, directory, trials):
        self.directory = directory
        self.trials = trials
        self.lock = threading.Lock()
        self.stop = threading.Event()
        self.cancel = threading.Event()
        self.gate = None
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
        if not path.is_file() or path.is_symlink() or path.parent.is_symlink():
            return None
        with self.lock:
            try:
                state = json.loads(path.read_bytes())
            except (OSError, ValueError, RecursionError):
                return None
            if not isinstance(state, dict) or state.get("id") != run_id or not isinstance(state.get("stage"), str):
                return None
            state.setdefault("startedAt", path.stat().st_mtime_ns // 1_000_000)
            if run_id != self.active and state["stage"] not in TERMINAL:
                state.update(stage="failed", error="这轮试验在服务重启前中断。可以提交一轮新的试验。")
                save_state(path.parent, state)
            gate = self.gate if run_id == self.active else None
        if "node" in state:
            live = state["stage"] in ("ready", "admitting", "admitted", "locked")
            state["health"] = gate.health() if live and gate else None
        if "market" in state and state["stage"] == "verified":
            try:
                check_record(path.parent, state, self.trials[state["market"]])
            except (OSError, ValueError, KeyError, TypeError, IndexError, AttributeError,
                    RecursionError, subprocess.SubprocessError):
                state.pop("evidence", None)
                state.pop("orders", None)
                state.update(stage="failed", artifacts={}, error="本轮签名材料缺失或复核失败。")
        return state

    def records(self, operators=False):
        active, history = None, []
        for directory in self.directory.iterdir():
            if not re.fullmatch("[a-f0-9]{32}", directory.name):
                continue
            state = self.get(directory.name)
            if (not state or not isinstance(state.get("market"), str)
                    or state["market"] not in self.trials or type(state["startedAt"]) is not int):
                continue
            if operators:
                if not any(p["id"] == state.get("node") for p in self.trials[state["market"]]["peers"]):
                    continue
                if state["stage"] not in TERMINAL:
                    active = state
                    continue
            elif state["stage"] != "verified":
                continue
            history.append(state)
        history.sort(key=lambda row: row["startedAt"], reverse=True)
        return {"active": active, "history": history} if operators else history

    def control(self, run_id, action):
        with self.lock:
            if self.active != run_id or not self.gate:
                raise Busy(self.active)
            path = self.directory / run_id
            state = json.loads((path / "state.json").read_bytes())
            if action == "run":
                if state["stage"] != "ready":
                    raise Busy(self.active)
                state["stage"] = "admitting"
                self.gate.proceed.set()
            else:
                state["stage"] = "stopping"
                self.cancel.set()
            save_state(path, state)
        return state

    def start(self, quantity, limit, market=None, first=None, node=None):
        with self.lock:
            if self.stop.is_set():
                raise RuntimeError("服务正在关闭。")
            if self.active:
                raise Busy(self.active)
            run_id = uuid.uuid4().hex
            path = self.directory / run_id
            path.mkdir(mode=0o700)
            state = dict(id=run_id, mode="live", stage="starting", quantity=quantity,
                         limit=limit, artifacts={}, startedAt=time.time_ns() // 1_000_000)
            if market:
                state.update(market=market["market"], first=first, nodes=market["nodes"])
            if node:
                state.update(node=node, health=None)
            save_state(path, state)
            self.gate = ValidatorGate(node) if node else None
            self.cancel = threading.Event()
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
                if self.cancel.is_set():
                    if fields["stage"] not in TERMINAL:
                        return
                    fields = ({"stage": "failed", "error": "服务关闭，本轮试验已中断。"}
                              if self.stop.is_set() else {"stage": "stopped"})
                state.update(fields)
                if state["stage"] in TERMINAL:
                    state["endedAt"] = time.time_ns() // 1_000_000
                state["artifacts"] = {
                    key: f"/api/runs/{path.name}/artifacts/{filename}"
                    for key, filename in PUBLIC_FILES.items()
                    if (path / "public-artifacts" / filename).is_file()
                    and (key != "proof" or state["stage"] == "verified")
                }
                save_state(path, state)
                if state["stage"] in TERMINAL:
                    self.active = None

        try:
            run_pilot(REPO, path, state["quantity"], state["limit"], update, self.cancel, gate=self.gate, **config)
            if state["stage"] not in TERMINAL:
                raise RuntimeError("试验结束时还未取得可验证的订单证明。")
        except IdleTimeout:
            update({"stage": "failed", "error": "节点已空闲 10 分钟，试验网络已自动关闭。"})
        except Exception as error:
            if not self.cancel.is_set():
                print(f"Pilot {path.name}: {error}", file=sys.stderr, flush=True)
            update({"stage": "failed", "error": "这轮试验未能完成。请查看展示服务终端中的原因，然后重试。"})
        finally:
            with self.lock:
                if self.active == path.name:
                    self.active = None

    def close(self):
        self.stop.set()
        with self.lock:
            self.cancel.set()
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
        if path in ("/api/validators", "/api/market-runs.json"):
            if not self.local_origin():
                return self.json(403, {"error": "请从本地 Pinomarket 页面读取节点记录。"})
            return self.json(200, self.server.runs.records(operators=path == "/api/validators"))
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
            if not self.local_origin():
                return self.json(403, {"error": "请从本地 Pinomarket 页面读取试验记录。"})
            run_id, filename = match.groups()
            state = self.server.runs.get(run_id)
            if state and filename is None:
                return self.json(200, state)
            if (state and filename in PUBLIC_FILES.values() and isinstance(state.get("artifacts"), dict)
                    and path in state["artifacts"].values()):
                location = self.server.runs.directory / run_id / "public-artifacts" / filename
                if not location.parent.is_symlink() and not location.is_symlink():
                    return self.send_file(location, "application/json", filename)
        self.json(404, {"error": "找不到这个页面或试验记录。"})

    def validator_action(self, body):
        action = self.path.rsplit("/", 1)[1]
        try:
            if action == "start":
                if (not isinstance(body, dict) or set(body) != {"market", "node"}
                        or not isinstance(body["market"], str) or body["market"] not in self.server.trials):
                    return self.json(400, {"error": "请选择已有市场及该市场中的验证节点。"})
                trial = self.server.trials[body["market"]]
                if not any(peer["id"] == body["node"] for peer in trial["peers"]):
                    return self.json(400, {"error": "请选择该市场中的验证节点。"})
                state = self.server.runs.start(7, trial["price"], trial, "bob", body["node"])
            else:
                if (not isinstance(body, dict) or set(body) != {"id"} or not isinstance(body["id"], str)
                        or not re.fullmatch("[a-f0-9]{32}", body["id"])):
                    return self.json(400, {"error": "需要有效的试验编号。"})
                state = self.server.runs.control(body["id"], action)
        except Busy as error:
            return self.json(409, {"error": "已有试验在运行或当前状态不允许此操作，请刷新查看。",
                                   "run_id": error.run_id})
        except RuntimeError as error:
            return self.json(503, {"error": str(error)})
        self.json(202, state)

    def do_POST(self):
        if self.path not in ("/api/runs", "/api/trades", "/api/market-trials",
                             "/api/validators/start", "/api/validators/run", "/api/validators/stop"):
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
        if self.path.startswith("/api/validators/"):
            return self.validator_action(order)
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
        server.runs = Runs(args.data_dir.resolve(), server.trials)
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

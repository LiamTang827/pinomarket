#!/usr/bin/env python3
"""Provision an isolated native Shutter + Primev devnet without sending workload transactions."""
import argparse
import ast
import http.server
import json
import os
import pathlib
import re
import shlex
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
EXEC = "http://127.0.0.1:18546"
SETTLEMENT = "http://127.0.0.1:18547"
PG = "pinomarket-primev-postgres"
ROLES = ["admin", "bootnode", "bidder", "provider-1", "provider-2", "provider-3"]
PROVIDERS = ROLES[3:]
LOCAL_HTTP = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def command(*argv, cwd=None, env=None):
    result = subprocess.run(argv, cwd=cwd, env=env, capture_output=True, text=True)
    if result.returncode:
        # The subprocess argument list can include a local signing key.
        raise RuntimeError(f"{pathlib.Path(argv[0]).name} exited with {result.returncode}\n"
                           f"{result.stderr}\n{result.stdout}")
    return result.stdout


def rpc(url, method, params=()):
    body = json.dumps({"jsonrpc": "2.0", "method": method, "params": list(params), "id": 1})
    request = urllib.request.Request(url, body.encode(), {"Content-Type": "application/json"})
    with LOCAL_HTTP.open(request, timeout=3) as response:
        result = json.load(response)
    if "error" in result:
        raise RuntimeError(f"{method}: {result['error']}")
    return result["result"]


def await_ready(action, name, seconds=45):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            value = action()
            if value is not False:
                return value
        except (OSError, RuntimeError):
            pass
        time.sleep(1)
    raise RuntimeError(f"{name} never became ready")


def write(path, value):
    tmp = path.with_name(path.name + ".pending")
    tmp.write_text(value)
    tmp.chmod(0o600)
    tmp.replace(path)


def save_json(path, value):
    write(path, json.dumps(value, indent=2) + "\n")


def load_json(path):
    return json.loads(path.read_text()) if path.exists() else {}


def start_process(argv, log, cwd=None):
    with log.open("ab") as stream:
        process = subprocess.Popen(argv, cwd=cwd, stdout=stream, stderr=stream,
                                   stdin=subprocess.DEVNULL, start_new_session=True)
    return process.pid


def start_anvil(work, binary, url, port, chain):
    try:
        existing = rpc(url, "eth_chainId")
    except OSError:
        existing = None
    state = work / f"anvil-{chain}.json"
    if existing is None:
        pid = start_process([binary, "--host", "127.0.0.1", "--port", str(port),
                             "--chain-id", str(chain), "--hardfork", "prague",
                             "--state", state, "--state-interval", "1"],
                            work / f"anvil-{chain}.log")
        write(work / f"anvil-{chain}.pid", f"{pid}\n")
        existing = await_ready(lambda: rpc(url, "eth_chainId"), f"Anvil {chain}")
    if int(existing, 16) != chain or not rpc(url, "web3_clientVersion").startswith("anvil/"):
        raise RuntimeError(f"unexpected execution node at {url}")


def postgres():
    exists = command("docker", "ps", "-aq", "--filter", f"name=^{PG}$").strip()
    if not exists:
        command("docker", "run", "-d", "--name", PG, "-p", "127.0.0.1:15432:5432",
                "-e", "POSTGRES_USER=shutter", "-e", "POSTGRES_PASSWORD=primev-local",
                "-e", "POSTGRES_DB=postgres", "-v", f"{PG}:/var/lib/postgresql/data",
                "postgres:16-alpine")
    elif command("docker", "inspect", "--format", "{{.State.Running}}", PG).strip() != "true":
        command("docker", "start", PG)
    await_ready(lambda: command("docker", "exec", PG, "pg_isready", "-U", "shutter"), "PostgreSQL")
    for i in range(1, 4):
        name = f"keyper_{i}"
        exists = command("docker", "exec", PG, "psql", "-U", "shutter", "-d", "postgres",
                         "-Atc", f"select 1 from pg_database where datname = '{name}'").strip()
        if not exists:
            command("docker", "exec", PG, "createdb", "-U", "shutter", name)


def beacon_metadata(work):
    url = "http://127.0.0.1:18548/eth/v1/beacon/genesis"

    def ready():
        with LOCAL_HTTP.open(url, timeout=2) as response:
            return int(json.load(response)["data"]["genesis_time"]) > 0

    try:
        if ready():
            return
    except OSError:
        pass
    pid = start_process([sys.executable, __file__, "_beacon"], work / "beacon-metadata.log")
    write(work / "beacon-metadata.pid", f"{pid}\n")
    await_ready(ready, "local Beacon metadata")


def serve_beacon_metadata():
    # Anvil supplies execution only. Primev's auxiliary validator service
    # needs genesis metadata, and there are no validator duties in this devnet.
    genesis = str(int(time.time()) - 12)

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path == "/eth/v1/beacon/genesis":
                payload = {"data": {"genesis_time": genesis}}
            elif re.fullmatch(r"/eth/v1/validator/duties/proposer/\d+", self.path):
                payload = {"data": []}
            else:
                self.send_error(404)
                return
            body = json.dumps(payload).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    http.server.ThreadingHTTPServer(("127.0.0.1", 18548), Handler).serve_forever()


def generate_template(shutter, kind, path):
    if not path.exists():
        command(shutter, kind, "generate-config", "--output", path)
        path.chmod(0o600)
    return path.read_text()


def toml_field(raw, name):
    return ast.literal_eval(re.search(rf"(?m)^{name} = (.+)$", raw).group(1))


def peer_id(raw):
    return re.search(r"(?m)^# Peer identity: /p2p/(\S+)", raw).group(1)


def keyper_templates(work, shutter):
    keys = work / "keys"
    results = []
    for i in range(1, 4):
        raw = generate_template(shutter, "primevkeyper", keys / f"keyper-{i}.toml")
        address = re.search(r"(?m)^# Ethereum address: (0x[0-9a-fA-F]{40})", raw).group(1)
        results.append((address, raw))
    return results


def deploy(work, native, shutter_contracts, foundry, admin, keypers, name, url):
    deployment = work / "deployment.json"
    deployed = load_json(deployment)
    if name in deployed:
        for address in deployed[name].values():
            if rpc(url, "eth_getCode", [address, "latest"]) == "0x":
                raise RuntimeError(f"{name} recorded contract has no code at {address}")
        return deployed[name]
    project = work / ("forge-" + name.lower())
    (project / "script").mkdir(parents=True, exist_ok=True)
    (project / "src").mkdir(exist_ok=True)
    script = "Deploy" + name
    shutil.copyfile(HERE / f"{script}.s.sol", project / "script" / f"{script}.s.sol")
    primev = native / "mev-commit" / "contracts"
    library = primev / "lib"
    if name == "Primev":
        remaps = [f"forge-std/={library / 'forge-std/src'}/",
                  f"@openzeppelin/contracts/={library / 'openzeppelin-contracts-upgradeable/lib/openzeppelin-contracts/contracts'}/",
                  f"@openzeppelin-contracts/={library / 'openzeppelin-contracts'}/",
                  f"@openzeppelin/contracts-upgradeable/={library / 'openzeppelin-contracts-upgradeable/contracts'}/",
                  f"primev/={primev / 'contracts/core'}/"]
    else:
        remaps = [f"forge-std/={shutter_contracts / 'lib/forge-std/src'}/",
                  f"openzeppelin/={shutter_contracts / 'lib/openzeppelin'}/",
                  f"shutter/={shutter_contracts / 'src/common'}/"]
    write(project / "foundry.toml", '[profile.default]\nsolc = "0.8.26"\nvia_ir = true\n'
          'optimizer = true\nevm_version = "cancun"\nremappings = ' + json.dumps(remaps) + "\n")
    env = dict(os.environ, DEVNET_ADMIN=admin["Address"],
               DEVNET_KEYPERS=",".join(address for address, _ in keypers))
    output = run_forge(foundry, project, script, url, admin, env)
    values = dict(re.findall(r"PINOMARKET_(\w+)\s+(0x[0-9a-fA-F]{40})", output))
    expected = {"Primev": {"ProviderRegistry", "BidderRegistry", "BlockTracker", "Oracle", "PreconfManager"},
                "Shutter": {"KeyperSet", "KeyperSetManager", "KeyBroadcast"}}[name]
    if set(values) != expected:
        raise RuntimeError(f"{name} deployment did not report the expected addresses")
    deployed[name] = values
    save_json(deployment, deployed)
    return values


def run_forge(foundry, project, script, url, admin, env, *flags):
    solc = foundry / "solc-0.8.26"
    compiler_flags = ["--use", solc] if solc.is_file() and os.access(solc, os.X_OK) else []
    return command(foundry / "forge", "script", f"script/{script}.s.sol:{script}",
                   "--rpc-url", url, "--private-key", admin["Private"], "--broadcast",
                   *compiler_flags, *flags, cwd=project, env=env)


def activate_shutter(work, foundry, admin, keypers, deployed):
    cast = foundry / "cast"
    manager = deployed["KeyperSetManager"]
    def view(signature, *args):
        output = command(cast, "call", "--rpc-url", EXEC, manager, signature, *args)
        return int(output.split()[0])

    if view("getNumKeyperSets()(uint64)") < 2:
        project = work / "forge-shutter"
        script = "DeployShutter"
        shutil.copyfile(HERE / f"{script}.s.sol", project / "script" / f"{script}.s.sol")
        env = dict(os.environ, DEVNET_KEYPER_SET_MANAGER=manager, DEVNET_KEY_BROADCAST=deployed["KeyBroadcast"],
                   DEVNET_KEYPERS=",".join(address for address, _ in keypers))
        run_forge(foundry, project, script, EXEC, admin, env, "--sig", "activate()")
    activation = view("getKeyperSetActivationBlock(uint64)(uint64)", "1")
    head = int(rpc(EXEC, "eth_blockNumber"), 16)
    if head < activation:
        rpc(EXEC, "anvil_mine", [hex(activation-head)])
    rpc(EXEC, "anvil_setIntervalMining", [2])


def call(cast, address, signature, *args):
    return command(cast, "call", "--rpc-url", SETTLEMENT, address, signature, *args).strip()


def send(cast, key, address, signature, *args, value=None):
    flags = ["--value", value] if value else []
    receipt = json.loads(command(cast, "send", "--json", "--rpc-url", SETTLEMENT,
                                 "--private-key", key["Private"], *flags, address, signature, *args))
    if receipt["status"] not in ("0x1", 1):
        raise RuntimeError(f"configuration transaction reverted: {signature}")


def register(cast, identity_tool, keys, settlement):
    registry = settlement["ProviderRegistry"]
    bidder = settlement["BidderRegistry"]
    records = {}
    for name in PROVIDERS:
        key = keys[name]
        address = key["Address"]
        if call(cast, registry, "providerRegistered(address)(bool)", address) != "true":
            send(cast, key, registry, "registerAndStake()", value="10ether")
        bls = key["BLSPub"]
        if bls.lower() not in call(cast, registry, "getBLSKeys(address)(bytes[])", address).lower():
            # Primev's 0xf0 BLS precompile is not available on stock Anvil.
            # Verify against the provider address locally, then use the original
            # registry's owner onboarding entrypoint for this local deployment.
            command(identity_tool, "--verify", address, bls, key["BLSProof"])
            send(cast, keys["admin"], registry, "overrideAddBLSKey(address,bytes)", address, "0x" + bls)
        if int(call(cast, bidder, "getDeposit(address,address)(uint256)", keys["bidder"]["Address"], address).split()[0]) == 0:
            send(cast, keys["bidder"], bidder, "depositAsBidder(address)", address, value="1ether")
        records[name] = address
    return records


def write_toml(path, data):
    def sections(values, scope=()):
        flat = [f"{key} = {json.dumps(value)}" for key, value in values.items() if not isinstance(value, dict)]
        entries = [("[" + ".".join(scope) + "]\n" if scope else "") + "\n".join(flat)] if flat else []
        for key, value in values.items():
            if isinstance(value, dict):
                entries.extend(sections(value, (*scope, key)))
        return entries
    write(path, "\n\n".join(sections(data)) + "\n")


def configurations(work, native, keys, keypers, settlement, deployed):
    shutter = native / "bin" / "rolling-shutter"
    cfg = work / "config"
    cfg.mkdir(exist_ok=True)
    if not (cfg / "shuttermint.toml").exists():
        command(shutter, "chain", "init", "--root", work, "--dev", "--role", "isolated-validator",
                "--listen-address", "tcp://127.0.0.1:27657", "--blocktime", "0.5", "--initial-eon", "0",
                "--genesis-keyper", ",".join(address for address, _ in keypers))
        data = (cfg / "config.toml").read_text()
        data = data.replace('tcp://0.0.0.0:26656', 'tcp://127.0.0.1:27656')
        write(cfg / "shuttermint.toml", data)

    boot = generate_template(shutter, "p2pnode", work / "keys" / "shutter-boot.toml")
    sequencer = generate_template(shutter, "p2pnode", work / "keys" / "sequencer.toml")
    bootaddr = "/ip4/127.0.0.1/tcp/23200/p2p/" + peer_id(boot)

    def p2p(raw, port, peers):
        return {"P2PKey": toml_field(raw, "P2PKey"), "ListenAddresses": [f"/ip4/127.0.0.1/tcp/{port}"],
                "Environment": "local", "DiscoveryNamespace": "primev-local",
                "CustomBootstrapAddresses": peers, "FloodSubDiscovery": {"Enabled": False}}

    write_toml(cfg / "shutter-p2p.toml", {"ListenMessages": True, "P2P": p2p(boot, 23200, [bootaddr])})
    for i, (_, raw) in enumerate(keypers, 1):
        write_toml(cfg / f"keyper-{i}.toml", {
            "InstanceID": 42, "DatabaseURL": f"postgres://shutter:primev-local@127.0.0.1:15432/keyper_{i}?sslmode=disable",
            "Primev": {"PrimevRPC": SETTLEMENT, "ProviderRegistryContract": settlement["ProviderRegistry"],
                       "SyncStartBlockNumber": 0, "SyncMonitorCheckInterval": 30},
            "Chain": {"Node": {"PrivateKey": toml_field(raw, "PrivateKey"), "EthereumURL": EXEC.replace("http:", "ws:")},
                      "Contracts": {"KeyperSetManager": deployed["KeyperSetManager"], "KeyBroadcastContract": deployed["KeyBroadcast"]}},
            "P2P": p2p(raw, 23200+i, [bootaddr]),
            "Shuttermint": {"ShuttermintURL": "http://127.0.0.1:27657",
                            "ValidatorPublicKey": toml_field(raw, "ValidatorPublicKey"),
                            "EncryptionKey": toml_field(raw, "EncryptionKey"),
                            "DKGPhaseLength": 8, "DKGStartBlockDelta": 3},
        })

    primev_boot = "/ip4/127.0.0.1/tcp/13512/p2p/" + keys["bootnode"]["Peer"]
    for name, port in zip(ROLES[1:], [13512, 13522, 13622, 13722, 13822]):
        keyfile = work / "keys" / (name + ".hex")
        write(keyfile, keys[name]["Private"] + "\n")
        config = {"p2p-addr": "127.0.0.1", "http-addr": "127.0.0.1", "rpc-addr": "127.0.0.1",
                  "p2p-port": port, "http-port": port+1, "rpc-port": port+2, "priv-key-file": str(keyfile),
                  "data-dir": str(work / "primev-data" / name),
                  "settlement-rpc-endpoint": SETTLEMENT, "settlement-ws-rpc-endpoint": SETTLEMENT.replace("http:", "ws:"),
                  "l1-rpc-url": EXEC, "beacon-api-url": "http://127.0.0.1:18548",
                  "provider-registry-contract": settlement["ProviderRegistry"], "bidder-registry-contract": settlement["BidderRegistry"],
                  "preconf-contract": settlement["PreconfManager"], "oracle-contract": settlement["Oracle"],
                  "block-tracker-contract": settlement["BlockTracker"], "shutter-sequencer-endpoint": "http://127.0.0.1:18080"}
        if name != "bootnode":
            config["bootnodes"] = [primev_boot]
        # JSON is a YAML subset understood by the native urfave YAML config reader.
        save_json(cfg / (name + ".yaml"), config)
    env = {"RPC_PORT": "18545", "API_PORT": "18080", "UPSTREAM_RPC_URL": EXEC.replace("http:", "ws:"),
           "GRPC_ADDR": "127.0.0.1:13524", "PRIMEV_PROVIDER_GRPC": "127.0.0.1:13624,127.0.0.1:13724,127.0.0.1:13824",
           "INSTANCE_ID": "42", "P2P_PORT": "23003", "BIDDER_NODE_ADDRESS": keys["bidder"]["Address"],
           "PRIMEV_PROVIDER_ADDRESSES": ",".join(keys[name]["Address"] for name in PROVIDERS),
           "KEYPER_SET_MANAGER_ADDRESS": deployed["KeyperSetManager"], "KEY_BROADCAST_ADDRESS": deployed["KeyBroadcast"],
           "P2P_KEY": toml_field(sequencer, "P2PKey"), "P2P_BOOTSTRAP_ADDRESSES": bootaddr,
           "PRIMEV_SEQUENCER_PEER_ID": peer_id(sequencer)}
    write(cfg / "local.env", "".join(f"{k}={shlex.quote(v)}\n" for k, v in env.items()))
    for i in range(1, 4):
        name = f"keyper_{i}"
        initialized = command("docker", "exec", PG, "psql", "-U", "shutter", "-d", name, "-Atc",
                              "select to_regclass('primev_commitment_votes') is not null").strip() == "t"
        if not initialized:
            command(shutter, "primevkeyper", "initdb", "--config", cfg / f"keyper-{i}.toml")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--work", type=pathlib.Path, required=True)
    parser.add_argument("--native", type=pathlib.Path, required=True)
    parser.add_argument("--foundry", type=pathlib.Path, required=True)
    parser.add_argument("--shutter-contracts", type=pathlib.Path, required=True)
    args = parser.parse_args()
    work, native, foundry, shutter_contracts = (p.resolve() for p in
        (args.work, args.native, args.foundry, args.shutter_contracts))
    work.mkdir(parents=True, exist_ok=True)
    (work / "keys").mkdir(exist_ok=True)
    postgres()
    start_anvil(work, foundry / "anvil", EXEC, 18546, 31337)
    start_anvil(work, foundry / "anvil", SETTLEMENT, 18547, 31338)
    beacon_metadata(work)
    keyfile = work / "keys" / "primev.json"
    keys = load_json(keyfile)
    if not keys:
        keys = json.loads(command(native / "bin" / "devnet-keys", *ROLES))
        save_json(keyfile, keys)
    keypers = keyper_templates(work, native / "bin" / "rolling-shutter")
    for url, addresses in [(EXEC, [keys["admin"]["Address"]] + [a for a, _ in keypers]),
                           (SETTLEMENT, [keys[n]["Address"] for n in ROLES])]:
        for address in addresses:
            if int(rpc(url, "eth_getBalance", [address, "latest"]), 16) == 0:
                rpc(url, "anvil_setBalance", [address, hex(100 * 10**18)])
    settlement = deploy(work, native, shutter_contracts, foundry, keys["admin"], keypers, "Primev", SETTLEMENT)
    print("Primev settlement contracts deployed.", flush=True)
    providers = register(foundry / "cast", native / "bin" / "devnet-keys", keys, settlement)
    print("Three providers registered and bidder funded.", flush=True)
    deployed = deploy(work, native, shutter_contracts, foundry, keys["admin"], keypers, "Shutter", EXEC)
    activate_shutter(work, foundry, keys["admin"], keypers, deployed)
    configurations(work, native, keys, keypers, settlement, deployed)
    save_json(work / "ready.json", {"execution_rpc": EXEC, "settlement_rpc": SETTLEMENT,
                                   "providers": providers, "keyper_databases": ["keyper_1", "keyper_2", "keyper_3"],
                                   "settlement": settlement, "shutter": deployed, "shutter_eon": 1})
    print(f"Local configuration and Keyper databases ready at {work / 'config'}.", flush=True)


if __name__ == "__main__":
    os.umask(0o077)
    os.environ["NO_PROXY"] = os.environ["no_proxy"] = ",".join(filter(None, (
        os.environ.get("NO_PROXY", os.environ.get("no_proxy", "")), "127.0.0.1", "localhost")))
    try:
        if sys.argv[1:] == ["_beacon"]:
            serve_beacon_metadata()
        main()
    except (RuntimeError, OSError, subprocess.SubprocessError) as error:
        print(error, file=sys.stderr)
        sys.exit(1)

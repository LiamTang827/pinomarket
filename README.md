# Pinomarket

**English** · [简体中文](README.zh-CN.md) · [Protocol guide](docs/LIVE_PROTOCOL.md)

**End-to-end EVM execution verified on local Anvil.** Pinomarket direct batching, common registration and the Shutter + Primev comparison completed 864 swaps across 126 full batches in 27 runs. At eight orders per batch, the three paths averaged **1.43, 0.47 and 0.80 swaps/s**, respectively. Mean order latency was **5.59, 17.04 and 10.05 seconds**, respectively. The client waited for every swap in a batch before submitting the next batch.

[Full-batch methodology (Chinese)](docs/experiments/full-batch/method.md) · [Throughput and latency curves](docs/experiments/full-batch/batch-curves.png) · [Summary CSV](docs/experiments/full-batch/curves.csv) · [Per-run data](docs/experiments/full-batch/verified-runs.json)

**Planned open-loop experiment.** At each fixed arrival rate, vary the batch limit and measure completed swaps per second, time from arrival to execution, and queue growth. The plan specifies the workload, measurement window and figures for each run. [Experiment instructions (Chinese)](docs/OPEN_LOOP_EXPERIMENT.zh-CN.md)

Pinomarket is a Go research prototype for ordering encrypted market orders. CometBFT locks a batch and its execution order before validators release decryption shares. A relay then submits the committee-signed batch to a Solidity market on Anvil.

## Protocols in this repository

| Path | What happens before decryption | Entry point |
| --- | --- | --- |
| Pinomarket direct batching | Nodes propagate signed ingress observations and admission promises. Once orders have sufficient evidence, nodes propose a sorted batch for CometBFT to lock. | `pinocchio network init -evm -direct-batch` · [Protocol details](docs/DIRECT_BATCH.zh-CN.md) |
| Pinomarket common registration | The client obtains an Aion-style time certificate and admission promises. Validators register an ordered list and lock the next prefix of the FIFO service queue. | `pinocchio network init -evm -ordering aion -ingress software` · [Protocol details](docs/LIVE_PROTOCOL.md) |
| Native Shutter + Primev | The upstream sequencer encrypts the transaction and bids through the official Primev bidder. Each patched Shutter Keyper requires valid commitments from three distinct providers for the same bid before releasing a share. | [Local setup and transaction walkthrough](scripts/primev-native/README.zh-CN.md) |

Pinomarket uses five validators by default, a four-signature quorum and a three-share decryption threshold. Ingress observations and time evidence use software clocks. The native comparison uses the upstream sequencer, bidder, providers and Keypers, plus a patch for the commitment threshold. In the local run a script relayed the released transaction to Anvil and checked its position against the commitment. Ethereum builder delivery and oracle settlement remain outside that run.

## Run Pinomarket on Anvil

Install Go, a C compiler, Foundry and `jq`. From the repository root, start Anvil in a separate terminal with `anvil --host 127.0.0.1 --port 8545`. Run the following in Bash. Use a fresh run directory and run the modes one at a time because they use the same default validator ports.

```bash
mkdir -p bin
./scripts/go.sh build -o bin/pinocchio ./cmd/pinocchio

MODE=direct  # Set to registered for common registration.
DIR="runs/pinomarket-$MODE"
RPC=http://127.0.0.1:8545
ENTRY=()
case "$MODE" in
  direct)     POLICY=(-direct-batch); ENTRY=(-entry node-1) ;;
  registered) POLICY=(-ordering aion -ingress software) ;;
esac

bin/pinocchio network init -dir "$DIR" -evm -service-capacity 1 \
  -window-blocks 120 "${POLICY[@]}"
bin/pinocchio network evm-config -dir "$DIR" > "$DIR/evm-config.json"
RELAYER=$(cast rpc --rpc-url "$RPC" eth_accounts | jq -r '.[0]')
TRADERS=$(jq -r '"[" + ([.traders[]] | join(",")) + "]"' "$DIR/evm-config.json")
SIGNERS=$(jq -r '"[" + (.signers | join(",")) + "]"' "$DIR/evm-config.json")
QUORUM=$(jq -r '.quorum' "$DIR/evm-config.json")

forge create evm/src/Market.sol:BatchMarket --rpc-url "$RPC" \
  --unlocked --from "$RELAYER" --broadcast \
  --constructor-args "$TRADERS" "$SIGNERS" "$QUORUM"
```

Set `MARKET` to the address printed by Forge. In the same shell, start the validators, open admission, submit one buy and relay the completed batch.

```bash
MARKET=0xYOUR_BATCH_MARKET_ADDRESS
CHAIN_ID=$(cast chain-id --rpc-url "$RPC")

PIDS=()
for i in {0..4}; do
  bin/pinocchio network node -config "$DIR/node$i.json" > "$DIR/node$i.log" 2>&1 &
  PIDS+=("$!")
done
trap 'kill "${PIDS[@]}" 2>/dev/null || true' EXIT

bin/pinocchio network ready -dir "$DIR"
bin/pinocchio network open -dir "$DIR"
bin/pinocchio network submit -dir "$DIR" "${ENTRY[@]}" -owner alice -nonce 0 \
  -kind buy -listing "evm:$CHAIN_ID:$MARKET" -quantity 100 -limit 90 \
  -out "$DIR/submission.json"
bin/pinocchio network evm-relay -dir "$DIR" -evm-rpc "$RPC" \
  -evm-market "$MARKET" -relay-from "$RELAYER" -timeout 180s
```

The relay reports the transaction hash and each order's swap or skip result. The application-only common-registration demo is available via `bash scripts/network-demo.sh runs/first-demo`. The [earlier Anvil evaluation](docs/ANVIL_EVALUATION.zh-CN.md) documents the plaintext and EVM batch workloads.

## Run the native Shutter + Primev comparison

Install Go, a C compiler, Python 3 and Foundry. Start Docker, then set `FOUNDRY_BIN` to the directory containing `anvil`, `forge` and `cast`.

```bash
FOUNDRY_BIN=/path/to/foundry/bin
scripts/primev-native.sh build runs/primev-native
scripts/primev-native.sh setup runs/primev-native runs/primev-native-env "$FOUNDRY_BIN"
scripts/primev-native.sh up runs/primev-native runs/primev-native-env/config
```

`setup` starts two local Anvil chains and PostgreSQL, deploys the contracts, registers and funds the providers and bidder, and initializes three Keyper databases. Keep `up` running in its terminal. Once the bidder lists three valid providers and the eon public key is on the execution chain, submit a signed transaction to the sequencer at `127.0.0.1:18545`. Retrieve the released transaction through the provider API, relay it to Anvil at `127.0.0.1:18546` and read the receipt. The [local setup guide](scripts/primev-native/README.zh-CN.md) lists the readiness checks, API commands and the local BLS registration procedure.

The `pinocchio primev` command is a separate self-contained prototype. Use `scripts/primev-native.sh` for comparisons against the upstream components.

## Code map

| Location | Responsibility |
| --- | --- |
| [internal/live](internal/live) | Ingress, batch formation, common registration, consensus state and EVM relay |
| [threshold](threshold) | Threshold encryption and verifiable decryption shares using Shutter shlib |
| [Market.sol](evm/src/Market.sol) | Plaintext swap and committee-signed batch entry points |
| [scripts/primev-native](scripts/primev-native) | Pinned upstream patches, contract deployment and local configuration |

Generated files under `runs/` include private keys and stay local. [Roadmap](ROADMAP.md) · [Third-party software](THIRD_PARTY.md)

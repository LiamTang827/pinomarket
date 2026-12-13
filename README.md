# Pinomarket

<a href="docs/assets/pinomarket-logo.png"><img src="docs/assets/pinomarket-logo-preview.jpg" alt="A fox and a cat frame the silhouette of Pinocchio" width="144"></a>

**English** · [简体中文](README.zh-CN.md) · [Protocol guide](docs/LIVE_PROTOCOL.md)

**Whitepaper v0.1** · [Read in Chinese](docs/whitepaper/Pinomarket-v0.1.zh-CN.md) · [PDF](docs/whitepaper/Pinomarket-v0.1.zh-CN.pdf)

Pinomarket is building a decentralized prediction market. Trade with demo points, run a local validator set and check how the network ordered two competing encrypted orders.

[Markets](https://liamtang827.github.io/pinomarket/) · [Validators](https://liamtang827.github.io/pinomarket/validators.html) · [Explorer](https://liamtang827.github.io/pinomarket/explorer.html) · [Order receipts](https://liamtang827.github.io/pinomarket/verify.html)

## Try the market in your browser

Start with **1,000 demo points**. Browse simulated future events, search by keyword or filter by category. Open an event, choose YES or NO, enter the number of shares and buy. You can sell shares you hold, review your portfolio and check your trade history. Each scenario uses fixed prices and simulated funds. Trading ends at the account ledger and does not settle against real-world event results.

The public market saves your account in this browser’s local storage. Simulated buys and sells update that account directly, without validator processing or committee signatures. The **排序验证** page offers signed evidence from three trials. Alice and Bob each request 7 of the 10 shares available at 60 demo cents. Alice buys 7 when she goes first and 3 when she goes second. In the third trial her 59-cent limit puts the offer out of reach. [Verified order archive](https://liamtang827.github.io/pinomarket/verify.html)

### Inspect a market's ordering trial

Each card links to a separate signed run. Compare the [Brazil certificate times and fills](https://liamtang827.github.io/pinomarket/#ordering/brazil) or inspect [each Bitcoin validator's contribution](https://liamtang827.github.io/pinomarket/#nodes/bitcoin). The count describes five or seven validator processes on one machine in a recorded run. It gives no information about current uptime or independent operators.

Each network fixes one listing ID, YES price, validator set and ordering policy at initialization. Earlier registered rounds keep priority. Within a round the network sorts eligible ciphertexts by certified ingress time, then by packet ID. The certificate cannot establish client click order. More signatures do not buy priority. The lottery example is hypothetical. Event text and resolution terms are outside the proof. Each trial has separate inventory and balances.

After building `bin/pinocchio`, run `python3 showcase/test_evidence.py` to audit all market archives. To record missing examples, use `python3 showcase/record_markets.py --jobs 2`. Each network uses a fresh local key set. The recorder copies only the public manifest and Alice's order proof into `examples/markets/<id>/`.

### Follow a validator through a batch

Open [Bitcoin · node-6](https://liamtang827.github.io/pinomarket/validators.html?market=bitcoin&node=node-6). Inspect its time vote, admission promise, inclusion in a selected list and decryption share for Alice's order. Open the batch to compare the two fills. [Explorer](https://liamtang827.github.io/pinomarket/explorer.html?market=bitcoin) accepts a batch ID, a ciphertext ID or a validator public key. Each run generates fresh keys, so the same slot can represent different signers.

The public site serves recorded trials. The browser checks Alice's admission promises against the supplied manifest with Web Crypto (Ed25519). The Go verifier checks the full order proof before publication and when indexing local runs. A successful browser check alone does not establish the locked order or the fill.

### Run the local market

On macOS or Linux, install Go 1.23+, a C compiler and Python 3.9+, then run this from the repository root. The first build downloads the pinned Go dependencies.

```sh
./scripts/showcase.sh
```

The local server persists one demo market account in its data directory. All browsers connected to that instance share its balance, positions and trade history. [Open the local market](http://127.0.0.1:8787/)

1. In the [local validator console](http://127.0.0.1:8787/validators.html?market=bitcoin&node=node-6), select a market and a slot. Click **启动本地节点**. The server starts all five or seven processes on this machine. Follow the selected process's key, connectivity and block height.
2. Click **发起测试批次** when ready. Bob and Alice each request seven YES shares from ten at the market's test price. The operator can stop the run. An idle network shuts down after ten minutes.
3. Once the batch finishes, the processes exit automatically. Open the result in [local Explorer](http://127.0.0.1:8787/explorer.html), check the signatures and follow a signer back to its contribution. Local history stays on your machine.

In [the local replay](http://127.0.0.1:8787/#ordering/brazil), switch which test wallet submits first and run a fresh network. Compare its verified fills against the original trial. Neither run changes your paper account.

On the local **排序验证** page you can submit a separate test order. The server signs with Alice’s test wallet and starts five validator processes. They admit the encrypted orders, lock the sequence and reveal the results. The proof can be checked after the nodes stop. [Local ordering trial](http://127.0.0.1:8787/verify.html) · [Private-network operator and trader guide](docs/ORDERING_PILOT.zh-CN.md#邀请其他人运行节点)

Use `--port 8788` to change the web port and `--data-dir runs/my-showcase` to change the data directory (default `runs/showcase`). Relative paths start at the repository root. For the ordering trial, `PINO_SHOWCASE_BASE_PORT` (default 36656) and `PINO_SHOWCASE_API_PORT` (default 38000) set the first consensus and application ports. Use Ctrl+C to stop the server.

## Try the ordering pilot

Run five validators, submit two encrypted orders for the same inventory, and verify the results after the validators stop. Requires Go, a C compiler and Python 3.

```sh
bash scripts/ordering-pilot.sh runs/first-pilot
```

To check an already completed order without starting validators, use the [offline example](docs/ORDERING_PILOT.zh-CN.md#先验一笔已经完成的订单).

An operator can run one preconfigured validator on a private network. A trader uses a separate test wallet. An observer can verify a completed order using a public proof and a previously trusted network manifest. Setup, roles and trust assumptions are in the [pilot guide](docs/ORDERING_PILOT.zh-CN.md).

## How an order is processed

1. **Encrypt and submit.** A wallet signs and encrypts a transaction, then sends the ciphertext to an ingress node.
2. **Record and order.** Peers calibrate latency with signed challenges and check the ingress timestamp. The client submits the ciphertext and timing certificate to multiple validators for admission. Within each registered round, certificate time determines order.
3. **Lock and reveal.** CometBFT finalizes the selected transactions and their exact order. Nodes release verifiable decryption shares. The transactions are processed in the locked order once the threshold is reached.

The ingress and clock components are software stand-ins. Signatures let peers check who issued a record and what it covers. Hardware-backed TEE/TNIC ingress, trusted time, and remote attestation require a separate hardware integration.

## Run locally

Install Go and a C compiler. The first build downloads pinned dependencies.

```sh
bash scripts/network-demo.sh runs/first-demo
./scripts/go.sh test ./...
```

Use a fresh run directory each time. The run directory also contains private keys. Share individual public receipts or audit results as needed.

## Anvil MEV evaluation

The local experiment compares plaintext swaps with encrypted orders executed by a signature-verified EVM batch. See the [evaluation and reproduction guide (Chinese)](docs/ANVIL_EVALUATION.zh-CN.md) for commands, receipt checks, and performance metrics.

## Code map

| Location | Responsibility |
| --- | --- |
| [internal/live](internal/live) | Nodes, ingress records, timing evidence, consensus state, and execution audit |
| [evm/src/Market.sol](evm/src/Market.sol) | Solidity markets used to compare plaintext swaps with committee-signed batch execution |
| [threshold](threshold) | Threshold encryption and decryption shares using Shutter shlib |
| [scripts/network-demo.sh](scripts/network-demo.sh) | Start the local validators, submit ciphertexts, and audit execution |

[Roadmap](ROADMAP.md) · [Third-party software](THIRD_PARTY.md)

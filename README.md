# Pinomarket

<a href="docs/assets/pinomarket-logo.png"><img src="docs/assets/pinomarket-logo-preview.jpg" alt="A fox and a cat frame the silhouette of Pinocchio" width="144"></a>

**English** · [简体中文](README.zh-CN.md) · [Protocol guide](docs/LIVE_PROTOCOL.md)

**Whitepaper v0.1** · [Read in Chinese](docs/whitepaper/Pinomarket-v0.1.zh-CN.md) · [PDF](docs/whitepaper/Pinomarket-v0.1.zh-CN.pdf)

Pinomarket is a decentralized prediction market project. Its Go prototype lets traders verify where their encrypted orders were placed and how much they received. A separate Solidity experiment on Anvil checks that a contract executes the committee-signed sequence. Both use simulated balances.

## Try the market in your browser

The [public order archive](https://liamtang827.github.io/pinomarket/) compares two verified orders. At a 60-cent limit, Alice bought the 3 shares remaining after Bob’s order. At a 59-cent limit, she bought zero because the asking price was 60. Both proofs are available to download. To submit your own demo order, launch the local showcase.

On macOS or Linux, install Go 1.23+, a C compiler and Python 3.9+, then run the launcher from the repository root. The first build downloads the pinned Go dependencies.

```sh
./scripts/showcase.sh
```

Open the [local showcase](http://127.0.0.1:8787). The read-only archive shows a completed order verified from its public proof and network manifest. To place a new order, choose Alice’s quantity and limit price. Bob also wants 7 of the 10 available shares, at a listing price of 60 demo cents each.

Each live run starts five validator processes on your computer. The local server holds Alice’s test wallet and signs for her. The nodes use software clocks and signed messages to record admission. Follow the order through batch locking and execution, then inspect its proof after the validators stop. For private-network participants who each hold their own validator or wallet configuration, see the [operator and trader guide](docs/ORDERING_PILOT.zh-CN.md#邀请其他人运行节点).

Use `--port 8788` to change the web port and `--data-dir runs/my-showcase` to change the data directory (default `runs/showcase`). Relative paths start at the repository root. To change the first consensus and application ports, set `PINO_SHOWCASE_BASE_PORT` (default 36656) and `PINO_SHOWCASE_API_PORT` (default 38000). Live runs use temporary demo keys. You can share the proof, receipt and public manifest from the results page. Use Ctrl+C to stop the server.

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

# Pinomarket

[English](README.md) · **简体中文** · [协议说明](docs/LIVE_PROTOCOL.zh-CN.md)

**已在本地 Anvil 完成端到端 EVM 验证。** Pinomarket 直接组批、共同登记和 Shutter + Primev 对照共完成 27 次满批运行，126 批共成交 864 单。每批 8 单时，三条路径的平均成交吞吐分别为 **1.43、0.47、0.80 单/秒**，每单平均等待分别为 **5.59、17.04、10.05 秒**。客户端等上一批全部成交后才发下一批。

[满批实验方法](docs/experiments/full-batch/method.md) · [三条曲线](docs/experiments/full-batch/batch-curves.png) · [汇总 CSV](docs/experiments/full-batch/curves.csv) · [逐次运行数据](docs/experiments/full-batch/verified-runs.json)

**下一轮持续来单实验（待执行）**固定发单速率，改变每批上限，测量实际成交吞吐、用户等待和队列积压。执行同学可按说明核对每轮的参数、计时边界和交付图表。[实验说明](docs/OPEN_LOOP_EXPERIMENT.zh-CN.md)

Pinomarket 是一个 Go 研究原型，用于排序加密市场订单。CometBFT 先锁定本批订单及其执行顺序，验证节点随后释放解密份额。中继收齐委员会签名后，把整批提交给 Anvil 上的 Solidity 市场合约。

## 仓库里的三条路径

| 路径 | 解密前发生什么 | 入口 |
| --- | --- | --- |
| Pinomarket 直接组批 | 节点传播签名接收记录和受理承诺。订单具备足够证据后，由节点提出已排序的候选批次，交给 CometBFT 锁定。 | `pinocchio network init -evm -direct-batch` · [直接组批说明](docs/DIRECT_BATCH.zh-CN.md) |
| Pinomarket 共同登记 | 客户端取得 Aion 式时间证书和受理承诺。验证节点共同登记有序列表，再锁定 FIFO 服务队列的队首订单。 | `pinocchio network init -evm -ordering aion -ingress software` · [共同登记说明](docs/LIVE_PROTOCOL.zh-CN.md) |
| 原生 Shutter + Primev | 上游 sequencer 加密交易，经官方 bidder 发出竞价。每个打了补丁的 Shutter Keyper 必须看到三个不同 provider 对同一竞价的有效承诺，才释放解密份额。 | [本地部署与发单步骤](scripts/primev-native/README.zh-CN.md) |

Pinomarket 默认使用五个验证节点。签名法定人数为四，解密门限为三。入口记录与时间证据使用软件时钟。原生对照使用上游 sequencer、bidder、provider 和 Keyper，三承诺门槛由 Keyper 补丁实现。本地单笔验证由脚本把解密交易提交给 Anvil，并根据回执核对承诺区块和交易位置。Ethereum builder 交付与 oracle 结算仍待验证。

## 在 Anvil 上运行 Pinomarket

准备 Go、C 编译器、Foundry 和 `jq`。从仓库根目录另开一个终端运行 `anvil --host 127.0.0.1 --port 8545`，然后在 Bash 里执行下面的命令。每次使用新的运行目录。两种模式默认使用相同的验证节点端口，请依次运行。

```bash
mkdir -p bin
./scripts/go.sh build -o bin/pinocchio ./cmd/pinocchio

MODE=direct  # 改成 registered 运行共同登记。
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

把 `MARKET` 换成 Forge 打印的合约地址。在同一个终端启动验证节点、打开受理窗口、发一笔买单，再运行中继。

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

中继会输出交易哈希及每单的成交或跳过结果。只想看共同登记的应用内执行时，可用 `bash scripts/network-demo.sh runs/first-demo`。[此前的 Anvil 对照](docs/ANVIL_EVALUATION.zh-CN.md) 记录了明文和签名批次的实验。

## 运行原生 Shutter + Primev 对照

准备 Go、C 编译器、Python 3 和 Foundry。启动 Docker 后，将 `FOUNDRY_BIN` 指向包含 `anvil`、`forge` 和 `cast` 的目录。

```bash
FOUNDRY_BIN=/path/to/foundry/bin
scripts/primev-native.sh build runs/primev-native
scripts/primev-native.sh setup runs/primev-native runs/primev-native-env "$FOUNDRY_BIN"
scripts/primev-native.sh up runs/primev-native runs/primev-native-env/config
```

`setup` 启动两条本地 Anvil 链和 PostgreSQL，部署合约、注册三个 provider、为 bidder 充值并初始化三个 Keyper 数据库。让 `up` 保持运行。等 bidder 查到三个有效 provider，且执行链上已有 eon 公钥，就可把已签名交易发给 `127.0.0.1:18545` 的 sequencer。再从 provider API 取回已解密交易，提交到 `127.0.0.1:18546` 的 Anvil 并查询回执。[本地部署说明](scripts/primev-native/README.zh-CN.md) 有就绪检查、API 命令和本地 BLS 登记方式。

`pinocchio primev` 是单独的本地原型。与上游组件做对比时使用 `scripts/primev-native.sh`。

## 从哪里看代码

| 位置 | 内容 |
| --- | --- |
| [internal/live](internal/live) | 入口、组批、共同登记、共识状态和 EVM 中继 |
| [threshold](threshold) | 使用 Shutter shlib 的门限加密与可验证的解密份额 |
| [Market.sol](evm/src/Market.sol) | 明文换币和委员会签名批次的两个合约入口 |
| [scripts/primev-native](scripts/primev-native) | 固定版本上游补丁、合约部署和本地配置 |

`runs/` 会生成私钥和运行数据，请保留在本机。[路线图](ROADMAP.md) · [GitHub 使用入门](docs/GITHUB_GUIDE.zh-CN.md) · [第三方依赖](THIRD_PARTY.md)

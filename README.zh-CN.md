# Pinomarket

<a href="docs/assets/pinomarket-logo.png"><img src="docs/assets/pinomarket-logo-preview.jpg" alt="狐狸和猫之间的留白勾勒出皮诺曹的侧脸" width="144"></a>

[English](README.md) · **简体中文** · [协议说明](docs/LIVE_PROTOCOL.zh-CN.md)

**白皮书 v0.1** · [阅读中文正文](docs/whitepaper/Pinomarket-v0.1.zh-CN.md) · [PDF](docs/whitepaper/Pinomarket-v0.1.zh-CN.pdf)

Pinomarket 的目标是做一个去中心化预测市场。这个仓库收录了用 Go 和 Solidity 实现的交易原型。钱包加密订单，验证者在解密前共同确定批内顺序，本地 Anvil 合约按委员会签名确认的顺序执行。实验市场使用模拟余额。

## 体验订单排序试验网

用五个验证者处理两笔竞争同一份库存的加密订单。节点关闭后，你仍能从公开证明里核对自己的批内位置和成交数量。需要 Go、C 编译器和 Python 3。

```sh
bash scripts/ordering-pilot.sh runs/first-pilot
```

也可以直接[离线核验一笔已完成的订单](docs/ORDERING_PILOT.zh-CN.md#先验一笔已经完成的订单)，无需启动节点。

参与者可以在私有网络中运行一个预配置的验证节点，用独立的测试钱包提交订单，或用事先取得的网络公钥清单离线核验结果。[节点参与与验单指南](docs/ORDERING_PILOT.zh-CN.md)

## 一笔订单如何执行

1. **加密提交。** 用户在钱包里签名并加密交易，再提交给入口节点。
2. **受理与排序。** 其他节点用校准后的时间验证入口声明。客户端取得时间证书后，将证书和密文发给多个节点受理。共识登记后，同轮按证书时间排序。
3. **锁定与揭示。** CometBFT 先确认本批交易及其精确顺序。解密节点再提交可验证的份额，达到门限后按锁定顺序处理交易。

受理和计时目前由本机软件模拟。签名可以核验记录来源与绑定关系。真实 TEE／TNIC、硬件可信时钟和远程证明需要在硬件环境中接入和验证。

## 本地运行

需要 Go 和 C 编译器。首次构建会下载固定版本的依赖。

```sh
bash scripts/network-demo.sh runs/first-demo
./scripts/go.sh test ./...
```

演示目录会生成密钥，提交到 GitHub 前只挑选需要分享的公开回执和审计结果。每次演示使用新的目录。

## Anvil 攻击与性能对照

[中文复现与读数说明](docs/ANVIL_EVALUATION.zh-CN.md) 包含明文抢跑／三明治、密文锁序到 EVM 结算、确认延迟、通信与 gas 统计。

## 从哪里看代码

| 位置 | 内容 |
| --- | --- |
| [internal/live](internal/live) | 节点、受理记录、时间证据、共识状态与执行审计 |
| [evm/src/Market.sol](evm/src/Market.sol) | 用于对照明文交易和签名批次执行的 Solidity 市场合约 |
| [threshold](threshold) | 使用 Shutter shlib 的门限加密和解密份额 |
| [scripts/network-demo.sh](scripts/network-demo.sh) | 从启动本地节点到审计执行结果的一键入口 |

[路线图](ROADMAP.md) · [GitHub 使用入门](docs/GITHUB_GUIDE.zh-CN.md) · [第三方依赖](THIRD_PARTY.md)

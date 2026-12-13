# Pinomarket

<a href="docs/assets/pinomarket-logo.png"><img src="docs/assets/pinomarket-logo-preview.jpg" alt="狐狸和猫之间的留白勾勒出皮诺曹的侧脸" width="144"></a>

[English](README.md) · **简体中文** · [协议说明](docs/LIVE_PROTOCOL.zh-CN.md)

**白皮书 v0.1** · [阅读中文正文](docs/whitepaper/Pinomarket-v0.1.zh-CN.md) · [PDF](docs/whitepaper/Pinomarket-v0.1.zh-CN.pdf)

Pinomarket 的目标是做一个去中心化预测市场。你可以用模拟积分交易，也可以在本机运行验证节点，核对两笔竞争同一份库存的加密订单如何排序和成交。

[市场](https://liamtang827.github.io/pinomarket/) · [验证节点](https://liamtang827.github.io/pinomarket/validators.html) · [批次浏览器](https://liamtang827.github.io/pinomarket/explorer.html) · [排序验证](https://liamtang827.github.io/pinomarket/verify.html)

## 在浏览器里下一笔测试订单

每个账户有 **1,000 个初始模拟积分**。浏览未来事件的模拟情景，按关键词搜索或按类别筛选。打开感兴趣的事件，选 YES 或 NO，填写份数并买入。持有的份额可以卖出，账户里可以查看持仓和每笔成交记录。每个情景的价格固定，交易只使用模拟积分，也不根据真实事件结果结算。

公开市场把账户保存在当前浏览器的本地存储中。普通买卖直接记入模拟账户，不经过验证节点处理或委员会签名。独立的「排序验证」页提供三轮试验的签名证明。Alice 和 Bob 同样各买 7 份，库存只有 10 份。每份报价 60 个模拟分币时，Alice 排第一买到 7 份，排第二买到 3 份。她将限价降到 59 分后，因低于卖价成交 0 份。[公开验单档案](https://liamtang827.github.io/pinomarket/verify.html)

### 查看某个市场的排序和验证节点

点市场卡片底部的**证书时间优先**，可以从同一批次的两笔密文追到证书时间、锁定高度和成交结果。点**验证节点**，可以逐个核对 Alice 订单的计时签名、受理承诺、被选中且收录该单的名单和解密份额。每张卡有自己的一次历史试验。五节点和七节点均为同机进程数，不能据此推断当前在线数或独立运营方数量。

| 示例 | 试验节点 | 时间签名门槛 | 受理承诺门槛 | 解密门槛 |
| --- | ---: | ---: | ---: | ---: |
| [巴西夺冠 · 排序回放](https://liamtang827.github.io/pinomarket/#ordering/brazil) | 5 | 4 | 4 | 3 |
| [比特币 · 验证节点](https://liamtang827.github.io/pinomarket/#nodes/bitcoin) | 7 | 5 | 5 | 4 |

每个试验网络在初始化时绑定一个市场标识、固定的 YES 报价、验证集和排序规则。已登记轮次按先后处理，同一轮合格订单按证书时间升序排列，时间相同按密文标识升序排列。证书时间取自经节点核验的入口声明，不能证明谁先点击了提交。签名数量、买入数量和限价不提高顺位。页面关于同轮抽签的说明只用于比较规则。

证明覆盖该试验的排序和执行。事件描述及裁定规则未签入。每个试验有独立的队列与余额，尚未实现共享抵押的跨市场交易。

### 从一个节点追到一笔订单

打开[比特币市场的 node-6](https://liamtang827.github.io/pinomarket/validators.html?market=bitcoin&node=node-6)，查看它对 Alice 这笔订单的四项贡献。点击「查看批次与签名」比较两笔成交。[批次浏览器](https://liamtang827.github.io/pinomarket/explorer.html?market=bitcoin)支持按批次编号、密文标识或节点公钥查找。每次试验都重新生成密钥，同名席位可能对应不同的签署人。

公开站展示已签名的历史记录。浏览器使用 Web Crypto（Ed25519），根据下载的网络清单核对 Alice 的受理承诺。仅凭这些承诺无法确认最终顺序和成交结果。发布公开档案和收录本地记录时，服务用 Go 验证器核对完整订单证明。

### 启动本地市场

在 macOS 或 Linux 上安装 Go 1.23 或更高版本、C 编译器和 Python 3.9 或更高版本，然后在仓库根目录运行以下命令。首次构建会下载固定版本的 Go 依赖。

```sh
./scripts/showcase.sh
```

本地服务将一个模拟市场账户保存在数据目录中。连接到同一服务的浏览器共享余额、持仓和成交记录。[打开本地市场](http://127.0.0.1:8787/)

1. 在[本地验证节点页](http://127.0.0.1:8787/validators.html?market=bitcoin&node=node-6)选择市场和席位，点「启动本地节点」。服务在同一台机器上启动全部 5 或 7 个进程，页面显示所选节点的公钥、连接状态和区块高度。
2. 就绪后点「发起测试批次」。Bob 和 Alice 各按该市场的测试报价买 7 份 YES，库存共 10 份。你可以手动停止，节点就绪后空闲 10 分钟也会自动关闭。
3. 批次结束后进程自动退出。点开结果，进入[本地批次浏览器](http://127.0.0.1:8787/explorer.html)核对签名，再点签署节点回到对应的贡献记录。本地历史只保存在本机。

在[本地市场回放](http://127.0.0.1:8787/#ordering/brazil)中，点击「让 Bob 先提交」可以交换提交顺序，启动一组新进程，按照同一价格和库存重跑。页面显示实际锁定的顺序，可切回历史记录比较。重跑不会修改模拟持仓或覆盖原始档案。

在本地「排序验证」页面，你还可以单独提交测试订单。服务器使用 Alice 的测试钱包签名，启动五个验证者进程。节点受理密文订单，锁定顺序并解密执行。节点关闭后仍可核对成交证明。[本地排序试验](http://127.0.0.1:8787/verify.html) · [私有网络参与指南](docs/ORDERING_PILOT.zh-CN.md#邀请其他人运行节点)

启动时加 `--port 8788` 可更改网页端口，`--data-dir runs/my-showcase` 可更改数据目录（默认 `runs/showcase`），相对路径从仓库根目录算起。排序试验的共识和应用服务起始端口分别由 `PINO_SHOWCASE_BASE_PORT`（默认 36656）和 `PINO_SHOWCASE_API_PORT`（默认 38000）设置。按 Ctrl+C 可停止服务。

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

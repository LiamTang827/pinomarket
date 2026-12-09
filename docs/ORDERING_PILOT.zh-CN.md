# 运行节点，核对自己的订单排在哪里

Pinomarket 的第一项服务是为加密订单确定一个可以复核的处理顺序。测试市场只有一张卖单，两个买家竞争库存。这个负载足以检验排序会怎样改变成交结果。测试使用模拟余额，演示所需的服务由验证节点本身提供。

## 先验一笔已经完成的订单

仓库附有一次五节点运行的[公开清单](../examples/ordering-pilot/manifest.json)和 [Alice 的订单证明](../examples/ordering-pilot/alice-proof.json)。在仓库根目录运行以下命令。首次编译需要下载依赖；之后可以断网验单。

```sh
./scripts/go.sh run ./cmd/pinocchio network verify-order-proof \
  -dir examples/ordering-pilot -proof examples/ordering-pilot/alice-proof.json \
  -packet-id 33dc83c1606b7fda48ac676fc4d928089b20bc698883a7560143523259ea9819
```

这笔订单是 `alice:0`，申请买入 7 份。验证器应返回第一批内第 2 位，部分成交 3 份，成本 180 个模拟分币。该网络的清单与证明随仓库版本一起固定，供复现这次实验。

## 自己启动五个节点

安装 Go 1.23 或更高版本、C 编译器和 Python 3。在仓库根目录运行下面的命令，输出目录请使用新路径。

```sh
bash scripts/ordering-pilot.sh runs/first-pilot
```

演示启动五个独立验证者进程。Bob 和 Alice 各用自己的钱包加密并提交一笔订单。验证节点对本轮订单共同登记、锁定批次，再释放解密份额。脚本取回两笔订单的证明，关闭五个节点，最后用观察者事先保存的公开清单重新验单。两位买家各买 7 份，卖家库存只有 10 份，同批第一位应成交 7 份、第二位应成交 3 份。运行后，在 `runs/first-pilot/observer/` 可找到回执、证明和核验结果。

终端分别显示客户端收到足额承诺所用的时间，以及从第一笔提交到两笔执行结果都被观测到的时间。后者含轮次、锁序、解密及轮询等待。这两项衡量当前运行；离线验单可以在任意稍后时刻完成。

## 邀请其他人运行节点

使用可相互访问的私有网络，例如由运营者管理的 VPN。示例中的五个 RFC 1918 地址需替换成各机器的实际地址。应用 API 和共识 RPC 使用 HTTP，将其访问范围限制在试验参与者。各机器需要适合本机系统的 pinocchio 程序。

```sh
./scripts/go.sh build -o bin/pinocchio ./cmd/pinocchio
bin/pinocchio network pilot-init -dir runs/private-pilot \
  -validators 'node-1=10.8.0.11,node-2=10.8.0.12,node-3=10.8.0.13,node-4=10.8.0.14,node-5=10.8.0.15' \
  -ordering aion -ingress software
```

默认端口按清单中节点的索引分配。第一个节点使用 26656（共识 P2P）、26657（共识 RPC）和 28000（应用 API）。随后每个节点的 P2P 和 RPC 端口增加 10，应用端口增加 1。

| 谁拿到什么 | 能做什么 |
| --- | --- |
| 每位运营者只领取自己的 `validators/<name>/` | 使用自己的密钥运行一个验证者，参与共识并为已锁定批次提供解密份额 |
| 每位交易者只领取自己的 `clients/<owner>/` | 读取公开配置、用自己的测试钱包签名并提交密文、保留受理回执 |
| 观察者领取 `public/manifest.json` | 从独立信任的来源核对网络清单后保存。之后无需钱包或节点私钥即可验单 |

建网工具集中生成初始配置，运行它的人有机会取得全套初始密钥。这一版支持4 到 10 位固定成员分别运行。五成员示例使用四份受理承诺和三份解密份额。开放加入、节点本地持有全程不外传的密钥和跨机器分布式密钥生成属于后续工作。同一验证者的签名密钥与共识状态只能在一个活动实例上使用；重启时沿用该实例的持久化目录。

通过私密渠道把每个目录交给对应角色。下面的路径以仓库根目录为例。五位运营者各自在自己的机器上启动程序，最后一个参数指向自己收到的配置。

```sh
bin/pinocchio network node -config validators/node-1/node.json
```

## 提交与核验

协调者持有公开清单，等待首批节点就绪，再打开一轮受理。交易者持有自己的客户端目录。以下命令分别在对应角色的机器上运行。

```sh
# 协调者
bin/pinocchio network ready -dir public -timeout 90s
bin/pinocchio network open -dir public

# Alice
bin/pinocchio network submit -dir clients/alice -owner alice -nonce 0 \
  -quantity 7 -limit 60 -out alice-receipt.json
bin/pinocchio network verify-receipt -dir clients/alice -packet alice-receipt.json
```

受理回执记录哪些节点签了承诺。用同一钱包再次下单时递增 nonce。交易者的受理轮次、可用额度及窗口结束时间都影响订单是否能进入本轮。

持有原始回执的人可请求导出证明。命令会等待这笔订单执行，然后从在线验证者取回可验证材料。将证明交给观察者，同时保留原始回执，以便确认核验的是自己提交的那一笔。

```sh
bin/pinocchio network order-proof -dir clients/alice \
  -receipt alice-receipt.json -out alice-proof.json -timeout 120s

# 观察者，使用事先保存的公开清单。此步骤可以断网运行。
bin/pinocchio network verify-order-proof -dir public \
  -proof alice-proof.json -receipt alice-receipt.json
```

核验输出中的 `service_number` 是批次号，`position` 从 1 开始，`result.filled` 是实际成交份数。同一份钱包签名的密文可能取得多个有效时间证书。Aion 模式会分别返回回执携带的 `receipt_time_proof_id` 和登记时采用的 `registered_time_proof_id`；后者对应实际排序依据。超时表示导出方在期限内未能拿到这笔订单的证明；保留原回执可以重试。证明包含该高度的应用状态快照，分享时会同时披露其中已经揭示的其他订单。观察者需从独立可信渠道确认创世清单。如果发件人同时提供一套从未见过的清单和证明，只能说明材料与这套清单相符。

## 排序承诺从什么时候生效

| 阶段 | 用户能据此判断什么 |
| --- | --- |
| 节点签署受理承诺 | 指定节点对同一轮、同一密文承担报送义务。达到门槛的回执在故障、有效性和清单规则等条件下支持本轮纳入 |
| 共识完成共同登记 | 同轮合格订单按配置的规则确定顺序，追加到已有队列的尾部。试验中的 Aion 风格配置使用节点认证的时间，相同时间按密文标识决定先后 |
| 共识锁定队首批次 | 批内位置固定，验证者随后发布本批的解密份额 |
| 共识确认执行结果 | 可以用受理回执、签名区块头和应用状态核对订单、批次、位置、成交或失败结果 |

钱包的点击时间、入口的观测时间和共识登记时间是三个不同的时刻。软件节点的时钟与延迟估计都有误差。节点离线、等待成批或排队都会延长确认时间。五成员配置按最多一名故障成员设计。三名解密成员如果串通，就具备提前解密的能力；回执本身也无法证明某个入口从未扣留过订单。固定成员的足额签名、解密门限和可用网络是协议继续推进的条件。这份证明覆盖 Pinomarket 共识应用的执行记录；Anvil 上合约成交的链上回执有单独的[实验与核对方法](ANVIL_EVALUATION.zh-CN.md)。

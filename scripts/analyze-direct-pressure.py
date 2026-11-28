#!/usr/bin/env python3
"""Aggregate real TestDirectPressure runs without mixing per-order and per-run quantiles."""

import argparse
import hashlib
import json
import math
import os
from pathlib import Path
from statistics import median


PROFILE = Path(__file__).resolve().parents[1] / "scenarios/direct/dual-ingress-pressure.json"
ROUTES = ("/submit", "/direct-gossip")
STAGES = ("send_to_certificate", "send_to_lock", "send_to_result")


def read_json(path):
    with path.open(encoding="utf-8") as stream:
        return json.load(stream)


def table(lines, headers, rows):
    lines.append("| " + " | ".join(headers) + " |")
    lines.append("| " + " | ".join("---" for _ in headers) + " |")
    lines.extend("| " + " | ".join(map(str, row)) + " |" for row in rows)
    lines.append("")


def fmt(value, digits=2):
    return "—" if value is None else f"{value:,.{digits}f}"


def seconds(ms):
    return fmt(ms / 1000 if ms is not None else None)


def middle(values):
    present = [v for v in values if v is not None]
    return median(present) if present else None


def load_runs(directory):
    runs = []
    for path in sorted(directory.glob("*/summary.json")):
        data = read_json(path)
        orders = read_json(path.with_name("orders.json"))
        if len(orders) != data["order_count"]:
            raise ValueError(f"{path.parent}: order count disagrees with orders.json")
        if len({row["packet_id"] for row in orders}) != len(orders):
            raise ValueError(f"{path.parent}: duplicate order ID in orders.json")
        metrics = read_json(path.with_name("metrics.json"))
        before = {sample["node"]: sample for sample in metrics["before"]}
        item_counts = {name: 0 for name in ("received", "with_observation_only", "with_attached_promise", "accepted_items")}
        by_node = {}
        for sample in metrics["after"]:
            node = sample["node"]
            if before[node]["process_started_at"] != sample["process_started_at"]:
                raise ValueError(f"{path.parent}/{node}: telemetry counters reset during run")
            for key in item_counts:
                item_counts[key] += sample["direct_gossip_items"][key] - before[node]["direct_gossip_items"][key]
            by_node[node] = {route: {key: sample["http"][route][key] - before[node]["http"][route][key]
                                     for key in ("requests", "request_body_bytes", "response_body_bytes")}
                             for route in ROUTES}
        if item_counts["with_observation_only"] + item_counts["with_attached_promise"] != item_counts["received"]:
            raise ValueError(f"{path.parent}: unexpected item counts")
        if not 0 <= item_counts["accepted_items"] <= item_counts["received"]:
            raise ValueError(f"{path.parent}: unexpected acknowledged item count")
        data["_items"] = item_counts
        data["_by_node"] = by_node
        data["_orders"] = orders
        data["_path"] = path.parent
        data["_id"] = path.parent.name
        runs.append(data)
    if not runs:
        raise ValueError(f"{directory}: no */summary.json")
    return runs


def stage_quantile(run, stage, quantile):
    stats = run["latencies_ms"][stage]
    return stats[quantile] if stats["n"] else None


def body_bytes(run, route):
    info = run["http"][route]
    return info["request_body_bytes"] + info["response_body_bytes"]


def at_last_dispatch(run):
    orders = run["_orders"]
    dispatched = [o for o in orders if o.get("send_ms") is not None]
    if not dispatched:
        return None, None, None
    last = max(o["send_ms"] for o in dispatched)
    unlocked = [o for o in dispatched if o.get("lock_ms") is None or o["lock_ms"] > last]
    ready = sum(o.get("certificate_ms") is not None and o["certificate_ms"] <= last
                for o in unlocked)
    result_times = [o["all_results_ms"] for o in dispatched if o.get("all_results_ms") is not None]
    drain = max(0, max(result_times) - last) if len(result_times) == run["order_count"] else None
    return len(unlocked), ready, drain



def interval_quantile(run, start, end, fraction):
    durations = sorted(o[end] - o[start] for o in run["_orders"]
                       if o.get(start) is not None and o.get(end) is not None)
    return durations[math.ceil(len(durations) * fraction) - 1] if durations else None


def batch_order_stats(run):
    orders = sorted((o for o in run["_orders"] if o.get("batch") and o.get("certified_score_unix_nano")),
                    key=lambda o: (o["batch"], o["position"]))
    keys = [(o["certified_score_unix_nano"], o["packet_id"]) for o in orders]
    within = cross = cross_total = 0
    example = None
    for j, later in enumerate(orders):
        for i in range(j):
            earlier = orders[i]
            if earlier["batch"] == later["batch"]:
                within += int(keys[i] > keys[j])
            else:
                cross_total += 1
                if keys[i] > keys[j]:
                    cross += 1
                    if example is None:
                        example = (earlier, later)
    return within, cross, cross_total, example


def order_example(run):
    order = next(o for o in run["_orders"] if o["order_id"] == 1)
    packet = order["packet_id"]
    start = order["send_ms"]
    rows = [("实际启动第一份投递", 0, "客户端")]
    for copy in order["copies"]:
        rows.append(("入口 ACK" if copy["accepted"] else "入口未接受", copy["returned_ms"] - start, copy["node"]))
    events = {}
    for trace in sorted(run["_path"].glob("node-*.jsonl")):
        with trace.open(encoding="utf-8") as stream:
            for line in stream:
                e = json.loads(line)
                event = e["event"]
                match_single = event == "certificate_ready" and e.get("order_id") == packet
                match_batch = event in ("lock_visible", "result_visible") and packet in e.get("order_ids", [])
                if match_single or match_batch:
                    if event not in events or e["unix_nano"] < events[event]["unix_nano"]:
                        events[event] = e
    for event, key, label in (("certificate_ready", "certificate_ms", "首次集齐四签"),
                              ("lock_visible", "lock_ms", "链上锁定首次可见"),
                              ("result_visible", "result_ms", "链上结果首次可见")):
        if order.get(key) is not None:
            item = events[event]
            detail = item["node"]
            if item.get("height"):
                detail += f'，高度 {item["height"]}'
            if event == "lock_visible":
                detail += f'，第 {order["batch"]} 批第 {order["position"]} 位'
            if event == "result_visible":
                detail += f'，业务结果 {order.get("result_status", "暂缺")}'
            rows.append((label, order[key] - start, detail))
    if order.get("all_results_ms") is not None:
        rows.append(("五个节点均有执行结果", order["all_results_ms"] - start, "全部五个节点"))
    return [[label, fmt(ms, 1), detail] for label, ms, detail in sorted(rows, key=lambda t: t[1])]


def report(runs, profile, allow_partial, figure=None):
    levels = profile["runs"]["emission_duration_seconds"]
    repeats = profile["runs"]["fresh_network_repeats_per_level"]
    by_level = {level: [r for r in runs if r["emission_seconds"] == level] for level in levels}
    if sum(map(len, by_level.values())) != len(runs):
        raise ValueError("unexpected emission duration; verify the run directory")
    if not allow_partial and any(len(group) != repeats for group in by_level.values()):
        raise ValueError(f"expected {repeats} runs each for {levels}; for an interim report use --partial")
    if any(r["order_count"] != profile["client"]["orders"] for r in runs):
        raise ValueError("unexpected workload size; verify the run directory")
    lines = [
        "# Pinomarket 双入口节点压力实验", "",
        f"已读取 {len(runs)} 次独立运行。每次向一个市场投递 {profile['client']['orders']} 笔密文订单。"
        "每笔并发发给两个入口，两个入口收到的密文与订单 ID 相同。"
        "五个节点可以各自形成候选批次，四份不同节点的受理承诺使一笔订单具备入批资格。"
        "每个满批锁定十笔，上一批执行结束后才能锁定下一批。", "",
        "## 按发送负载比较", "",
        "每档重复等权。延迟列先在每次运行内计算分位数，再取同档各次分位数的中位数，单位为秒。"
        "发单负载按订单数除以配置发送窗口计算。锁定和最终结果按唯一订单计数，业务成交另列。", "",
    ]
    total = sum(r["order_count"] for r in runs)
    total_results = sum(r["all_node_outputs"] for r in runs)
    total_fills = sum(r["fills"] for r in runs)
    ingress_bytes, peer_bytes = (sum(body_bytes(r, route) for r in runs) for route in ROUTES)
    lines[4:4] = [f"五个节点均已产生结果的订单共 {total_results}/{total} 笔，其中有记录的业务成交为 {total_fills} 笔。"
                  f"两条应用路由合计 {(ingress_bytes + peer_bytes) / (1024 ** 2):,.2f} MiB 正文，"
                  f"其中 {peer_bytes / (1024 ** 2):,.2f} MiB 来自节点间传播。", ""]
    level_rows = []
    for level, group in by_level.items():
        if not group:
            continue
        pairs = []
        for stage in STAGES:
            quantiles = (seconds(middle(stage_quantile(r, stage, q) for r in group)) for q in ("p50", "p95"))
            pairs.append(" / ".join(quantiles))
        level_rows.append([f"{level} s", fmt(profile["client"]["orders"] / level), len(group),
                           f'{sum(r["all_node_outputs"] for r in group)}/{sum(r["order_count"] for r in group)}',
                           *pairs, fmt(middle(body_bytes(r, "/direct-gossip") / (1024 * r["order_count"])
                                               for r in group))])
    table(lines, ["窗口", "笔/秒", "重复", "五节点均有结果/投递", "四签 P50 / P95",
                  "锁定 P50 / P95", "结果 P50 / P95", "节点间正文 KiB/笔（中位）"], level_rows)
    if figure:
        lines += [f"![三档发送负载下的延迟与节点间通信开销](<{figure}>)", "",
                  "图中的终态延迟取五个节点均有结果的时刻，上表的结果延迟取首个节点可见的时刻。", ""]
    example_run = runs[0]
    lines += ["## 跟踪一笔实际订单", "",
              f'固定选取首场运行 {example_run["_id"]} 中的第 1 笔订单，时间从首次实际投递起算。'
              "表中的“链上可见”指节点完成相应状态的提交。不同节点可以在不同时间观测到同一提交。", ""]
    table(lines, ["事件", "距首次投递（毫秒）", "观测位置"], order_example(example_run))
    lines += ["## 单笔订单在哪个阶段等待", "",
              "在每笔订单上分别计算两个事件的时间差，再在同档内取各次运行 P50、P95 的中位数。"
              "第一段包含候选批次传播、等待空闲批次及锁定交易获得共识确认。"
              "第二段包含解密份额传播与执行确认。单位为秒。", ""]
    stage_rows = []
    for level, group in by_level.items():
        if group:
            intervals = [seconds(middle(interval_quantile(r, start, end, q) for r in group))
                         for start, end in (("certificate_ms", "lock_ms"), ("lock_ms", "result_ms"))
                         for q in (0.50, 0.95)]
            stage_rows.append([level, *intervals])
    table(lines, ["窗口（秒）", "四签到锁定 P50", "四签到锁定 P95",
                  "锁定到结果 P50", "锁定到结果 P95"], stage_rows)
    if all(by_level.values()):
        low, high = max(levels), min(levels)
        comparison = []
        for key, desc in (("send_to_certificate", "投递到四签"), ("send_to_lock", "投递到批次锁定")):
            a = middle(stage_quantile(r, key, "p95") for r in by_level[low])
            b = middle(stage_quantile(r, key, "p95") for r in by_level[high])
            if a is not None and b is not None:
                comparison.append(f"{desc}的 P95 从 {seconds(a)} 秒变为 {seconds(b)} 秒")
        if comparison:
            lines += [f"将同样 100 笔的发送窗口从 {low} 秒压缩到 {high} 秒，" + "，".join(comparison) + "。", ""]
    lines += ["## 每次运行的完成情况", "",
              "ACK 按入口请求计数。四签、锁定、执行按订单分别计数。"
              "执行完成包括有明确业务结果的拒单。事后状态校验在截止后读取各节点的状态，忽略空块造成的高度差。限价买单每笔买一份，市场仅有十份初始库存。", ""]
    table(lines, ["运行", "窗口（秒）", "ACK/投递请求", "四签观测", "已锁定", "首节点有结果", "五节点均有结果", "成交",
                  "事后状态一致", "审计通过", "停止原因"],
          [[r["_id"], r["emission_seconds"], f'{r["client_acks"]}/{r["client_attempts"]}',
            r["certified"], r["locked"], r["outputs"], r["all_node_outputs"], r["fills"],
            "是" if r["state_agreement"] else "否", "是" if r["audit_ok"] else "否",
            r["stop_reason"]] for r in runs])
    lines += ["## 发完最后一笔时的积压", "",
              "在客户端实际发出最后一笔的时刻，逐单检查当时已观测到的锁定与四签。最大发送偏差是实际启动第一份副本相对于计划发送时刻的最大延后。"
              "待锁定总数包括尚在收集签名的订单。其内已四签的订单可分散于不同节点的本地候选集合。"
              "排空时间从最后一笔实际发出算到全部订单的执行结果在五个节点都可见，未排空留空。", ""]
    rows = []
    for r in runs:
        pending, ready, drain = at_last_dispatch(r)
        lock = [seconds(stage_quantile(r, "send_to_lock", q)) for q in ("p50", "p95")]
        times = [(o["send_ms"], o["scheduled_ms"]) for o in r["_orders"] if o.get("send_ms") is not None]
        span = max(t[0] for t in times) - min(t[0] for t in times) if times else None
        max_lag = max(t - sched for t, sched in times) if times else None
        rows.append([r["_id"], r["emission_seconds"], seconds(span), fmt(max_lag, 1),
                     *lock, pending, ready, seconds(drain),
                     r["order_count"] - r["locked"], r["order_count"] - r["all_node_outputs"]])
    table(lines, ["运行", "窗口（秒）", "实际首末发送跨度（秒）", "最大发送偏差（毫秒）", "锁定 P50（秒）", "锁定 P95（秒）", "发完时待锁定",
                  "其中已四签", "排空（秒）", "结束时未锁定", "结束时五节点未齐"], rows)
    lines += ["## 批内与跨批排序", "",
              "按链上锁定的批次与位置取前后两笔，若后一笔的证书排序分更早，就记一对逆序。"
              "排序分来自该笔最终入链证书中不同节点报告时间的第二早值，同分用密文 ID 决胜。"
              "跨批的比较用来检验不同批次拼接后的实际表现。仅凭排序分无法判断提议者当时是否已收到被比较订单的四份承诺。", ""]
    rows, examples = [], []
    for r in runs:
        if not r["audit_ok"]:
            rows.append([r["_id"], "—", "—", "—", "—"])
            continue
        within, cross, total, ex = batch_order_stats(r)
        rows.append([r["_id"], within, cross, total, fmt(100 * cross / total) + "%" if total else "—"])
        if ex:
            earlier, later = ex
            examples.append(f'{r["_id"]} 的订单 {earlier["order_id"]} 在第 {earlier["batch"]} 批锁定，'
                            f'订单 {later["order_id"]} 在第 {later["batch"]} 批锁定，后者的排序分排在前者之前。')
    table(lines, ["运行", "批内逆序对", "跨批逆序对", "可比较跨批对数", "跨批逆序比例"], rows)
    if examples:
        lines += [examples[0], ""]
    lines += ["## 应用层通信", "",
              "按五个接收节点的 HTTP 处理器计数求和。各路由的正文均含请求和响应，使用 MiB（1,048,576 字节）。"
              "同一个 HTTP 请求只在接收端计一次。每笔分摊以注入的唯一订单数为分母。", ""]
    table(lines, ["运行", "入口请求数", "入口失败", "入口正文 MiB", "节点间请求数",
                  "节点间失败", "节点间正文 MiB", "两路由 KiB/笔"],
          [[r["_id"], r["http"][ROUTES[0]]["requests"], r["http"][ROUTES[0]]["failures"],
            fmt(body_bytes(r, ROUTES[0]) / (1024 ** 2), 3), r["http"][ROUTES[1]]["requests"],
            r["http"][ROUTES[1]]["failures"], fmt(body_bytes(r, ROUTES[1]) / (1024 ** 2), 3),
            fmt(sum(body_bytes(r, route) for route in ROUTES) / (1024 * r["order_count"]))]
           for r in runs])
    lines += ["## 一个节点间请求带了多少条订单消息", "",
              "一条消息携带一笔原始密文的材料。可解码且批大小有效的条目按实际收件次数计数，同一订单传播给不同节点、或重发，都会增加总数。"
              "每个节点给同一对端的一个 HTTP 请求最多装 12 条。若首轮传播时本节点已签受理承诺，同一条就能携带密文、观察和承诺。“附受理签名”按携带承诺的消息条数计，“接受”包含幂等接收的重复项。", ""]
    rows = []
    for r in runs:
        items = r["_items"]
        seen = items["received"]
        requests = r["http"]["/direct-gossip"]["requests"]
        rows.append([r["_id"], seen, items["with_observation_only"], items["with_attached_promise"],
                     items["accepted_items"], fmt(items["accepted_items"] * 100 / seen) + "%" if seen else "—",
                     fmt(seen / requests) if requests else "—", fmt(seen / r["order_count"])])
    table(lines, ["运行", "收到条目", "仅观察记录", "附受理签名", "接收成功", "接收成功率",
                  "条目/节点间请求", "条目/投递订单"], rows)
    lines += ["## 每个节点承接的负荷", "",
              "下表将各次运行累加到节点。入口投递数体现客户端主动选择，节点间接收次数包括其他节点的传播与重试。"
              "同一个请求可携带多份订单或签名。", ""]
    rows = []
    for node in profile["network"]["validators"]:
        ingress = sum(r["_by_node"][node]["/submit"]["requests"] for r in runs)
        peer = [r["_by_node"][node]["/direct-gossip"] for r in runs]
        gossip = sum(v["requests"] for v in peer)
        peer_bytes = sum(v["request_body_bytes"] + v["response_body_bytes"] for v in peer)
        rows.append([node, ingress, gossip, fmt(peer_bytes / (1024 ** 2), 3)])
    table(lines, ["节点", "收到的入口请求", "收到的节点间请求", "节点间正文 MiB"], rows)
    lines += ["## 测量范围", "",
              "- 注入前一次性构造并序列化 100 份密文，每笔的两次发送共用同一份字节。压测客户端采用整场实验的截止时间，普通 RequestJSON 客户端另有 4 秒超时。发单延迟从实际启动投递算起，排除客户端预加密时间。",
              "- 发送、资格与锁定是三个事件。客户端实际启动投递后，节点可以从入口或其他节点取得同一份密文。节点独立核验和签名。四签时间取首个记下四份有效承诺的节点。锁定与结果延迟取五个节点中最早提交相应状态变化的时刻。",
              "- 仅统计有对应事件的延迟样本。每次运行的原始订单记录保留未发生的事件，完成情况和结束时剩余笔数另列。",
              "- 节点和客户端运行于同一台主机，使用软件记录观察时间。注入单向固定延迟的链路为客户端到各入口（5、15、25、35、50 毫秒）及节点间应用层 HTTP（20 毫秒）。共识网络使用本机链路。",
              "- 表中通信量覆盖 /submit 与 /direct-gossip 的应用正文。HTTP 头部、传输层、CometBFT 共识和 RPC、EVM 以及状态查询均在该口径之外。测量读取运行前后的累计计数，增量按处理器结束时归属，在途请求可能跨采样边界。",
              "- 各档使用同一组 100 笔订单、入口组合和相对发送时刻。该实验观测短时负载对这套原型的影响。持续吞吐上限、跨市场隔离、恶意节点和公平性的安全性质需要各自的实验或证明。", ""]
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path, help="directory containing run subdirectories")
    parser.add_argument("--output", type=Path, required=True, help="output Markdown file")
    parser.add_argument("--partial", action="store_true", help="allow missing replicates")
    args = parser.parse_args()
    series_path = args.directory / "series.json"
    if series_path.exists():
        series = read_json(series_path)
        fingerprint = series["source_sha256"]["scenarios/direct/dual-ingress-pressure.json"]
        if hashlib.sha256(PROFILE.read_bytes()).hexdigest() != fingerprint:
            parser.error("scenario file differs from the recorded fingerprint")
        if not args.partial and ("finished_at" not in series or any(r.get("exit_code") != 0 for r in series["runs"])):
            parser.error("series did not finish cleanly; use --partial to inspect recorded runs")
    figure = args.directory / "pressure-results.png"
    figure_ref = os.path.relpath(figure, args.output.parent) if figure.is_file() else None
    text = report(load_runs(args.directory), read_json(PROFILE), args.partial, figure_ref)
    args.output.write_text(text, encoding="utf-8")


if __name__ == "__main__":
    main()

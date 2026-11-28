"""Plot the nine serial direct-batch experimental runs from their saved summaries."""

import argparse
import json
from pathlib import Path
from statistics import median

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt


WINDOWS = (30, 10, 2)
STAGES = (
    ("send_to_certificate", "First four-signature certificate", "#0072B2"),
    ("send_to_lock", "First committed lock", "#D55E00"),
    ("send_to_all_results", "Result at all five nodes", "#008568"),
)


def read_runs(directory):
    series = json.loads((directory / "series.json").read_text())
    trials = series["runs"]
    if "finished_at" not in series or len(trials) != 9 or len({r["name"] for r in trials}) != 9:
        raise ValueError("The chart requires all nine serial trials to have finished.")
    groups = {window: [] for window in WINDOWS}
    for trial in trials:
        run = json.loads((directory / trial["name"] / "summary.json").read_text())
        if (trial["exit_code"] != 0 or run["run"] != trial["name"] or
                run["emission_seconds"] != trial["seconds"] or not run["audit_ok"] or
                not run["state_agreement"] or run["order_count"] != 100 or
                run["all_node_outputs"] != 100 or not run["complete"] or
                any(run["latencies_ms"][k]["n"] != 100 for k, _, _ in STAGES)):
            raise ValueError(f"{trial['name']}: incomplete data or failed audit")
        groups[run["emission_seconds"]].append(run)
    if any(len(group) != 3 for group in groups.values()):
        raise ValueError("Expected three independent repeats at each emission window.")
    return groups


def draw_series(ax, groups, measure, color, label=None, offset=0):
    samples = [[measure(run) for run in groups[window]] for window in WINDOWS]
    centers = [index + offset for index in range(len(WINDOWS))]
    for center, repeats in zip(centers, samples):
        ax.scatter([center - 0.11, center - 0.055, center + 0.07], repeats, s=21,
                   facecolors="white", edgecolors=color, linewidths=1, zorder=3)
    ax.plot(centers, [median(ys) for ys in samples], color=color, marker="D",
            markersize=5, linewidth=1.6, label=label, zorder=4)


def main():
    args = argparse.ArgumentParser(description=__doc__)
    args.add_argument("directory", type=Path, help="series directory with finished series.json")
    directory = args.parse_args().directory
    groups = read_runs(directory)
    fig, (latency, traffic) = plt.subplots(1, 2, figsize=(9.5, 4.75),
                                           gridspec_kw={"width_ratios": [1.6, 1]})
    fig.subplots_adjust(left=.082, right=.978, top=.89, bottom=.22, wspace=.36)
    for ax in (latency, traffic):
        ax.spines[["right", "top"]].set_visible(False)
        ax.spines[["left", "bottom"]].set_color("#81909B")
        ax.grid(axis="y", color="#DDE3E7", linewidth=.8)
        ax.set_axisbelow(True)
        ax.tick_params(length=0, pad=6, labelsize=9)
        ax.set_xlim(-.22, 2.22)
        ax.set_xticks([0, 1, 2], ["3.33", "10", "50"])
        ax.set_xlabel("Offered load (orders/s)", labelpad=9)

    for i, (key, label, color) in enumerate(STAGES):
        draw_series(latency, groups, lambda run: run["latencies_ms"][key]["p50"] / 1000,
                    color, label, offset=(i - 1) * .027)
    latency.set_title("Time from client dispatch", loc="left", fontsize=13, fontweight="bold", pad=12)
    latency.set_ylabel("Per-run median latency (s)")
    latency.set_ylim(bottom=0)
    latency.legend(frameon=False, loc="upper left", fontsize=8)

    def peer_kib(run):
        route = run["http"]["/direct-gossip"]
        return (route["request_body_bytes"] + route["response_body_bytes"]) / (1024 * run["order_count"])

    draw_series(traffic, groups, peer_kib, "#70438D")
    traffic.set_title("Node-to-node traffic", loc="left", fontsize=13, fontweight="bold", pad=12)
    traffic.set_ylabel("Peer HTTP body (KiB/order)")
    traffic.margins(y=.22)
    fig.text(.082, .062, "Open points show independent runs. Filled diamonds show medians across three runs.",
             fontsize=9, color="#33414B")
    fig.text(.082, .022, "100 unique orders per run. Peer traffic covers /direct-gossip request and response bodies.",
             fontsize=8, color="#4B5A64")
    fig.savefig(directory / "pressure-results.png", dpi=200, facecolor="white")
    plt.close(fig)


if __name__ == "__main__":
    main()

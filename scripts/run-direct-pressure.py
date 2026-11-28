"""Run the fixed dual-ingress experiment sequentially, using fresh validators per trial."""

import argparse
import hashlib
import json
import os
import platform
import shutil
import subprocess
import tempfile
from datetime import datetime, timezone
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
PROFILE = ROOT / "scenarios/direct/dual-ingress-pressure.json"
GO = ROOT / "scripts/go.sh"


def timestamp():
    return datetime.now(timezone.utc).isoformat()


def fingerprints():
    paths = [ROOT / "go.mod", ROOT / "go.sum", PROFILE, Path(__file__).resolve()]
    for directory in ["internal", "protocol", "threshold"]:
        paths.extend((ROOT / directory).rglob("*.go"))
    return {
        str(path.relative_to(ROOT)): hashlib.sha256(path.read_bytes()).hexdigest()
        for path in sorted(paths)
    }


def write_record(path, record):
    temporary = path.with_suffix(".tmp")
    temporary.write_text(json.dumps(record, indent=2) + "\n")
    temporary.replace(path)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="new output directory")
    parser.add_argument("--base-port", type=int, default=43656)
    args = parser.parse_args()
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=False)
    profile = json.loads(PROFILE.read_text())
    schedule = profile["runs"]["repeat_execution_order_seconds"]
    head = None
    if (ROOT / ".git").exists() and shutil.which("git"):
        result = subprocess.run(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True, capture_output=True)
        if result.returncode == 0:
            head = result.stdout.strip()
    record = {
        "started_at": timestamp(),
        "git_head": head,
        "source_sha256": fingerprints(),
        "go_version": subprocess.check_output([GO, "version"], text=True).strip(),
        "system": platform.system(),
        "system_release": platform.release(),
        "machine": platform.machine(),
        "cpu_count": os.cpu_count(),
        "schedule": schedule,
        "runs": [],
    }
    record_path = output / "series.json"
    write_record(record_path, record)
    with tempfile.TemporaryDirectory(prefix="pino-pressure-bin-") as build:
        executable = Path(build) / "live.test"
        subprocess.run([GO, "test", "-c", "-o", executable, "./internal/live"], cwd=ROOT, check=True)
        for repeat, sequence in enumerate(schedule, 1):
            for seconds in sequence:
                number = len(record["runs"]) + 1
                name = f"run-{number:02d}-r{repeat}-{seconds}s"
                env = dict(os.environ, PINO_PRESSURE="1", PINO_PRESSURE_SECONDS=str(seconds),
                           PINO_PRESSURE_OUT=str(output), PINO_PRESSURE_RUN=name,
                           PINO_PRESSURE_PORT=str(args.base_port + (number - 1) * 30))
                trial = {"name": name, "seconds": seconds, "started_at": timestamp()}
                record["runs"].append(trial)
                write_record(record_path, record)
                print(f"{trial['started_at']} start {name}", flush=True)
                with (output / (name + ".log")).open("w") as log:
                    result = subprocess.run([executable, "-test.run=^TestDirectPressure$",
                                             "-test.timeout=8m", "-test.v"], cwd=ROOT / "internal/live",
                                            env=env, stdout=log, stderr=subprocess.STDOUT)
                trial.update(finished_at=timestamp(), exit_code=result.returncode)
                write_record(record_path, record)
                print(f"{trial['finished_at']} end {name} exit={result.returncode}", flush=True)
                if result.returncode:
                    raise SystemExit(f"inspect {output / (name + '.log')} before continuing")
    record["finished_at"] = timestamp()
    write_record(record_path, record)


if __name__ == "__main__":
    main()

"""Build the static market and export independently verified orders for Pages."""
import argparse
import json
from pathlib import Path
import shutil

from server import EXAMPLE, PUBLIC_FILES, REPO, STATIC, load_example, market_archive, verify_example


LIMIT_EXAMPLE = REPO / "examples" / "ordering-pilot-limit"
LIMIT_PACKET = "95c4f80a54d0cca58210bb5df04283e4cd49ebeea2d1b240ea654c3fd23ce1ce"
FIRST_EXAMPLE = REPO / "examples" / "ordering-pilot-first"
FIRST_PACKET = "b4e65217fbb459eed232606f78aadccf983e4822acfb91ee67b07d4309376749"


def write_example(output, example, source, artifact_dir, api_name):
    artifacts = output / artifact_dir
    artifacts.mkdir(parents=True, exist_ok=True)
    for kind in example["artifacts"]:
        filename = PUBLIC_FILES[kind]
        shutil.copyfile(source / filename, artifacts / filename)
        example["artifacts"][kind] = f"./{artifact_dir}/{filename}"
    example["archive_only"] = True
    (output / "api" / api_name).write_text(json.dumps(example, indent=2) + "\n", encoding="utf-8")


def export_archive(output):
    trials, files = market_archive()
    example = load_example()
    limit_example = verify_example(LIMIT_EXAMPLE, LIMIT_PACKET, 7, 59)
    first_example = verify_example(FIRST_EXAMPLE, FIRST_PACKET, 7, 60)
    first_order = first_example["orders"][0]
    if (first_order["position"] != 1 or first_order["result"] != {
            "order": "alice:0", "status": "filled", "filled": 7, "cost_cents": 420}):
        raise ValueError("The first-position example must fully fill Alice's seven shares for 420 cents")
    output.mkdir(parents=True, exist_ok=True)
    if any(output.iterdir()):
        raise ValueError(f"Choose an empty directory for the public export: {output}")

    # Both the marketplace and the verifier use this flag to choose the static data path.
    archive_marker = '<meta name="pinomarket-mode" content="archive">'
    for route, (source, _media_type) in STATIC.items():
        if route == "/":
            continue
        destination = output / route.lstrip("/")
        destination.parent.mkdir(parents=True, exist_ok=True)
        if route.endswith(".html"):
            head, marker, body = source.read_text(encoding="utf-8").partition("<head>")
            if not marker:
                raise ValueError(f"Cannot mark {route} as an archive: <head> is missing")
            destination.write_text(f"{head}{marker}\n  {archive_marker}{body}", encoding="utf-8")
        else:
            shutil.copyfile(source, destination)

    (output / "api").mkdir()
    (output / "api" / "market-evidence.json").write_text(json.dumps(trials) + "\n", encoding="utf-8")
    for route, source in files.items():
        destination = output / route.lstrip("/")
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source, destination)
    write_example(output, example, EXAMPLE, "artifacts", "example.json")
    write_example(output, limit_example, LIMIT_EXAMPLE, "artifacts/limit", "limit-example.json")
    write_example(output, first_example, FIRST_EXAMPLE, "artifacts/first", "first-example.json")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="directory for the public site")
    export_archive(parser.parse_args().output)

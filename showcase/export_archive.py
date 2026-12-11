"""Build a read-only Pages site from two independently verified orders."""
import argparse
import json
from pathlib import Path
import shutil

from server import EXAMPLE, PUBLIC_FILES, REPO, STATIC, WEB, load_example, verify_example


LIMIT_EXAMPLE = REPO / "examples" / "ordering-pilot-limit"
LIMIT_PACKET = "95c4f80a54d0cca58210bb5df04283e4cd49ebeea2d1b240ea654c3fd23ce1ce"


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
    example = load_example()
    limit_example = verify_example(LIMIT_EXAMPLE, LIMIT_PACKET, 7, 59)
    output.mkdir(parents=True, exist_ok=True)
    if any(output.iterdir()):
        raise ValueError(f"Choose an empty directory for the public export: {output}")

    html = (WEB / "index.html").read_text(encoding="utf-8")
    head, marker, body = html.partition("<head>")
    if not marker:
        raise ValueError("Cannot mark the shared HTML as an archive: <head> is missing")
    archive_marker = '<meta name="pinomarket-mode" content="archive">'
    (output / "index.html").write_text(f"{head}{marker}\n  {archive_marker}{body}", encoding="utf-8")

    for route, (source, _media_type) in STATIC.items():
        if route in ("/", "/index.html"):
            continue
        destination = output / route.lstrip("/")
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source, destination)

    (output / "api").mkdir()
    write_example(output, example, EXAMPLE, "artifacts", "example.json")
    write_example(output, limit_example, LIMIT_EXAMPLE, "artifacts/limit", "limit-example.json")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="directory for the public site")
    export_archive(parser.parse_args().output)

#!/usr/bin/env python3
"""Package Shiori release assets.

The release workflow builds and pushes the multi-arch image, then runs:

  shiori_release.py bundles --version 1.1.0 --image ghcr.io/xiaotwu/shiori@sha256:... \
      --manifest manifest.json --out dist/release
  shiori_release.py checksums dist/release

`bundles` writes the small-team bundle (compose.yaml pinned to the image),
the full Compose bundle and the image lock. `checksums` writes SHA256SUMS
for every file in a directory, desktop installers included.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
# Fixed timestamp so the same inputs give byte-identical archives.
ZIP_TIME = (2026, 1, 1, 0, 0, 0)
VERSION_PATTERN = re.compile(r"^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$")
IMAGE_PATTERN = re.compile(r"^[a-z0-9./-]+(?::[A-Za-z0-9._-]+)?(?:@sha256:[0-9a-f]{64})?$")

SMALL_IMAGE_LINE = '    image: "${SHIORI_IMAGE:-shiori-server:local}"'
SMALL_BUILD_BLOCK = "    build:\n      context: .\n      dockerfile: Dockerfile\n"
SMALL_USAGE = "#   docker compose -f docker-compose.small.yml up -d --build --wait"


class ReleaseError(Exception):
    pass


def small_compose(source: str, image: str) -> str:
    """The small-team Compose file, pinned to a published image, as compose.yaml."""
    if SMALL_IMAGE_LINE not in source or SMALL_BUILD_BLOCK not in source or SMALL_USAGE not in source:
        raise ReleaseError("docker-compose.small.yml no longer matches the release packager; update shiori_release.py")
    text = source.replace(SMALL_IMAGE_LINE, f'    image: "${{SHIORI_IMAGE:-{image}}}"')
    text = text.replace(SMALL_BUILD_BLOCK, "")
    text = text.replace(SMALL_USAGE, "#   docker compose up -d --wait")
    text = text.replace("see docs/guide/small-team.md", "see INSTALL.md")
    return text


def full_env_example(source: str, image: str) -> str:
    return source.rstrip("\n") + f"\n\n# The published application image for this release.\nSHIORI_IMAGE={image}\n"


def small_install(version: str, image: str) -> str:
    return f"""# Shiori {version} for a small team

Shiori runs on one machine with Docker. You need Docker Desktop (Mac,
Windows) or Docker Engine with the Compose plugin (Linux).

1. Unzip this folder where you want Shiori to live.
2. In a terminal, from this folder, run:

       docker compose up -d --wait

3. Open http://localhost:8080 and create the first account. It becomes
   the administrator.

Shiori generates its own database password, keeps uploads in a Docker
volume and backs itself up every 24 hours. Administration (account menu)
shows health, backups and who may sign up.

To let teammates in, put a `.env` file next to `compose.yaml`:

    SHIORI_PUBLIC_URL=http://192.168.1.20:8080

and run `docker compose up -d --wait` again. For HTTPS, backups, restore
and upgrades, see https://xiaotwu.github.io/Shiori/guide/small-team.html

Image: {image}
"""


def full_install(version: str, image: str) -> str:
    return f"""# Shiori {version} full stack

This bundle runs Shiori with PostgreSQL, Redis, SeaweedFS and a worker.
For a single machine and a small team, the small-team bundle is simpler.

1. Check the download: `sha256sum -c SHA256SUMS --ignore-missing`.
2. Copy `.env.example` to `.env` and set unique secrets
   (`openssl rand -hex 32`). Keep SHIORI_IMAGE as given.
3. Start the stack:

       docker compose --env-file .env up --no-build --wait

Open http://localhost:8080. Before inviting people, set up HTTPS and test a
backup: https://xiaotwu.github.io/Shiori/guide/docker.html

Image: {image}
"""


def platform_digests(manifest: dict) -> dict[str, str]:
    """Per-platform image digests from an OCI index, skipping attestations."""
    digests = {}
    for entry in manifest.get("manifests", []):
        platform = entry.get("platform") or {}
        os_name, arch = platform.get("os"), platform.get("architecture")
        if not os_name or not arch or os_name == "unknown":
            continue
        name = f"{os_name}/{arch}" + (f"/{platform['variant']}" if platform.get("variant") else "")
        digests[name] = entry["digest"]
    return digests


def write_zip(path: Path, files: dict[str, str]) -> None:
    with zipfile.ZipFile(path, "w", compression=zipfile.ZIP_DEFLATED) as archive:
        for name in sorted(files):
            info = zipfile.ZipInfo(name, date_time=ZIP_TIME)
            info.external_attr = 0o644 << 16
            info.compress_type = zipfile.ZIP_DEFLATED
            archive.writestr(info, files[name])


def bundles(version: str, image: str, manifest: dict | None, out: Path, root: Path = ROOT) -> list[Path]:
    if not VERSION_PATTERN.match(version):
        raise ReleaseError(f"version must look like 1.2.3 or 1.2.3-rc.1, not {version!r}")
    if not IMAGE_PATTERN.match(image):
        raise ReleaseError(f"not an image reference: {image!r}")
    out.mkdir(parents=True, exist_ok=True)
    read = lambda name: (root / name).read_text(encoding="utf-8")

    small = out / f"shiori-{version}-small-team.zip"
    write_zip(small, {
        "shiori/compose.yaml": small_compose(read("docker-compose.small.yml"), image),
        "shiori/INSTALL.md": small_install(version, image),
    })

    full = out / f"shiori-{version}-compose.zip"
    write_zip(full, {
        "shiori/docker-compose.yml": read("docker-compose.yml"),
        "shiori/docker-compose.meetings.yml": read("docker-compose.meetings.yml"),
        "shiori/.env.example": full_env_example(read(".env.example"), image),
        "shiori/INSTALL.md": full_install(version, image),
    })

    lock = out / f"shiori-{version}-images.lock.json"
    lock.write_text(json.dumps({
        "version": version,
        "image": image,
        "platforms": platform_digests(manifest or {}),
    }, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return [small, full, lock]


def checksums(directory: Path) -> Path:
    lines = []
    for path in sorted(p for p in directory.iterdir() if p.is_file() and p.name != "SHA256SUMS"):
        digest = hashlib.sha256()
        with path.open("rb") as handle:
            for chunk in iter(lambda: handle.read(1 << 20), b""):
                digest.update(chunk)
        lines.append(f"{digest.hexdigest()}  {path.name}\n")
    if not lines:
        raise ReleaseError(f"no files to checksum in {directory}")
    target = directory / "SHA256SUMS"
    target.write_text("".join(lines), encoding="utf-8")
    return target


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    make = commands.add_parser("bundles", help="write the Compose bundles and image lock")
    make.add_argument("--version", required=True)
    make.add_argument("--image", required=True, help="image reference, ideally pinned by digest")
    make.add_argument("--manifest", type=Path, help="OCI index JSON from docker buildx imagetools inspect --raw")
    make.add_argument("--out", type=Path, required=True)
    sums = commands.add_parser("checksums", help="write SHA256SUMS for a directory")
    sums.add_argument("directory", type=Path)
    args = parser.parse_args(argv)
    try:
        if args.command == "bundles":
            manifest = json.loads(args.manifest.read_text(encoding="utf-8")) if args.manifest else None
            for path in bundles(args.version, args.image, manifest, args.out):
                print(path)
        else:
            print(checksums(args.directory))
    except ReleaseError as error:
        print(f"error: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))

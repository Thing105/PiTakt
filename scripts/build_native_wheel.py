"""Wrap a compiled Linux PiTakt binary and dashboard in a pip wheel."""

import argparse
import base64
import csv
import hashlib
import io
import json
import re
import struct
import subprocess
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

ROOT = Path(__file__).resolve().parents[1]
DIST = "pitakt_native"
VERSION = "0.3.0.dev25"
PLATFORMS = {"amd64": ("linux_x86_64", 62), "arm64": ("linux_aarch64", 183)}
ASSETS = (
    "index.html",
    "app.js",
    "app.css",
    "pitakt-icon.png",
    "ntfy-google-play.png",
    "ntfy-app-store.png",
)


def license_files(binary):
    """Include license files from the toolchain and linked Go modules."""

    def go(*args):
        return subprocess.check_output(["go", *args], cwd=ROOT / "native", text=True)

    notices = {"LICENSE": (ROOT / "LICENSE").read_bytes()}
    goroot = Path(go("env", "GOROOT").strip())
    for path in (goroot / "LICENSE", goroot / "PATENTS"):
        if path.is_file():
            notices[f"third_party/go/{path.name}"] = path.read_bytes()
    details = go("version", "-m", str(binary.resolve()))
    for line in details.splitlines():
        columns = line.split()
        if len(columns) < 3 or columns[0] != "dep":
            continue
        _, module, version, *_ = columns
        metadata = json.loads(go("mod", "download", "-json", f"{module}@{version}"))
        directory = Path(metadata["Dir"])
        files = [
            path
            for path in directory.iterdir()
            if path.is_file()
            and path.name.upper().startswith(
                ("LICENSE", "LICENCE", "COPYING", "NOTICE", "PATENTS")
            )
        ]
        if not files:
            raise ValueError(f"No license notice found for {module}@{version}")
        folder = module.replace("/", "__")
        for path in sorted(files):
            notices[f"third_party/{folder}/{path.name}"] = path.read_bytes()
    return notices


def build(binary, arch, directory, notices, version=VERSION):
    platform, machine = PLATFORMS[arch]
    code = binary.read_bytes()
    if (
        len(code) < 64
        or code[:6] != b"\x7fELF\x02\x01"
        or struct.unpack_from("<H", code, 18)[0] != machine
    ):
        raise ValueError(f"Expected a 64-bit little-endian Linux ELF binary for {arch}")
    tag = f"py3-none-{platform}"
    info = f"{DIST}-{version}.dist-info"
    license_headers = "".join(f"License-File: {name}\n" for name in notices)
    files = [
        (f"{DIST}/__init__.py", (ROOT / "native/launcher.py").read_bytes(), 0o644),
        (f"{DIST}/pitakt", code, 0o755),
        *(
            (
                f"{DIST}/static/{name}",
                (ROOT / "pitakt/static" / name).read_bytes(),
                0o644,
            )
            for name in ASSETS
        ),
        (
            f"{info}/METADATA",
            (
                "Metadata-Version: 2.4\n"
                f"Name: pitakt-native\nVersion: {version}\n"
                "Summary: Experimental compiled PiTakt Linux system monitor\n"
                f"Requires-Python: >=3.9\n{license_headers}\n"
            ).encode(),
            0o644,
        ),
        *(
            (f"{info}/licenses/{name}", content, 0o644)
            for name, content in notices.items()
        ),
        (
            f"{info}/WHEEL",
            (
                f"Wheel-Version: 1.0\nGenerator: pitakt-native-wheel\nRoot-Is-Purelib: false\nTag: {tag}\n"
            ).encode(),
            0o644,
        ),
        (
            f"{info}/entry_points.txt",
            b"[console_scripts]\npitakt-native = pitakt_native:main\n",
            0o644,
        ),
    ]
    record = io.StringIO(newline="")
    writer = csv.writer(record, lineterminator="\n")
    for path, data, _mode in files:
        checksum = (
            base64.urlsafe_b64encode(hashlib.sha256(data).digest()).decode().rstrip("=")
        )
        writer.writerow((path, f"sha256={checksum}", len(data)))
    writer.writerow((f"{info}/RECORD", "", ""))
    files.append((f"{info}/RECORD", record.getvalue().encode(), 0o644))

    directory.mkdir(parents=True, exist_ok=True)
    wheel = directory / f"{DIST}-{version}-{tag}.whl"
    with ZipFile(wheel, "w") as archive:
        for path, data, mode in files:
            entry = ZipInfo(path)
            entry.create_system = 3
            entry.external_attr = (0o100000 | mode) << 16
            archive.writestr(entry, data, compress_type=ZIP_DEFLATED)
    return wheel


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--arch", choices=PLATFORMS, required=True)
    parser.add_argument("--output", type=Path, default=ROOT / ".native-build")
    parser.add_argument(
        "--release-tag", default="", help="Optional vMAJOR.MINOR.PATCH tag"
    )
    args = parser.parse_args()
    if args.release_tag and not re.fullmatch(
        r"v(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}", args.release_tag
    ):
        parser.error("--release-tag must be vMAJOR.MINOR.PATCH")
    try:
        version = args.release_tag[1:] if args.release_tag else VERSION
        print(
            build(
                args.binary, args.arch, args.output, license_files(args.binary), version
            )
        )
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        parser.error(str(error))


if __name__ == "__main__":
    main()

"""Initialize credentials and serve PiTakt as an unprivileged user."""

import argparse
import getpass
import logging
import os
import threading
import time
from pathlib import Path

from waitress import serve

from .config import Config
from .metrics import Collector
from .web import create_app


def main():
    parser = argparse.ArgumentParser(prog="pitakt")
    parser.add_argument(
        "--data-dir", type=Path, default=Path.home() / ".config" / "pitakt"
    )
    commands = parser.add_subparsers(dest="command", required=True)
    init = commands.add_parser("init")
    init.add_argument("--username", default="admin")
    commands.add_parser("serve")
    args = parser.parse_args()
    if not hasattr(os, "getuid") or os.getuid() == 0:
        parser.error("Use an unprivileged Linux account.")
    os.umask(0o077)

    try:
        if args.command == "init":
            password = getpass.getpass("Password (12–256 characters): ")
            if password != getpass.getpass("Confirm password: "):
                parser.error("Passwords do not match.")
            Config.create(args.data_dir, args.username, password)
            print("PiTakt configuration initialized.")
            return
        cfg = Config(args.data_dir)
    except FileExistsError:
        parser.error("This directory already has credentials.")
    except FileNotFoundError:
        parser.error("Configuration is missing. Run pitakt init first.")
    except (OSError, ValueError):
        parser.error(
            "Cannot read or write a valid configuration in the data directory."
        )

    collector = Collector()
    snapshot = None
    stop = threading.Event()

    def sample():
        nonlocal snapshot
        while not stop.is_set():
            start = time.monotonic()
            try:
                snapshot = collector.sample(cfg.data)
            except (OSError, ValueError):
                logging.warning("System sample unavailable.")
            stop.wait(max(0.1, cfg.data["interval"] - (time.monotonic() - start)))

    worker = threading.Thread(target=sample, name="pitakt-sampler", daemon=True)
    worker.start()
    try:
        serve(
            create_app(cfg, lambda: snapshot),
            host=cfg.data["host"],
            port=cfg.data["port"],
            threads=2,
            connection_limit=32,
            channel_timeout=15,
            max_request_header_size=8192,
            max_request_body_size=4096,
            expose_tracebacks=False,
            ident="PiTakt",
        )
    finally:
        stop.set()
        worker.join(timeout=3)


if __name__ == "__main__":
    main()

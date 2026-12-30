"""Initialize credentials and serve PiTakt as an unprivileged user."""

import argparse
import getpass
import logging
import os
import signal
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
    history = None
    if cfg.data["history"]["enabled"]:
        from .history import History

        history = History(args.data_dir, cfg.data["history"])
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
            else:
                if history is not None:
                    history.sample(snapshot, start)
            stop.wait(max(0.1, cfg.data["interval"] - (time.monotonic() - start)))

    def terminate(_signal, _frame):
        raise KeyboardInterrupt

    worker = threading.Thread(target=sample, name="pitakt-sampler", daemon=True)
    previous_handler = signal.signal(signal.SIGTERM, terminate)
    try:
        worker.start()
        serve(
            create_app(cfg, lambda: snapshot, history),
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
    except KeyboardInterrupt:
        pass
    finally:
        stop.set()
        if worker.ident is not None:
            worker.join(timeout=3)
        if history is not None and not worker.is_alive():
            history.flush(int(time.time()))
        signal.signal(signal.SIGTERM, previous_handler)


if __name__ == "__main__":
    main()

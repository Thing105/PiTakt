"""Measure an isolated 0.2 instance on Linux with history enabled."""

import argparse
import json
import os
import secrets
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
from contextlib import closing
from http.cookiejar import CookieJar
from pathlib import Path
from urllib.error import URLError
from urllib.request import HTTPCookieProcessor, Request, build_opener

from pitakt.config import FIELDS, Config, save
from pitakt.history import MAX_PAGES, MAX_POINTS, History


def proc_memory(pid):
    fields = {}
    for line in Path(f"/proc/{pid}/status").read_text().splitlines():
        key, value = line.split(":", 1)
        if key in {"VmRSS", "VmSwap"}:
            fields[key] = int(value.split()[0])
    return fields["VmRSS"], fields["VmSwap"]


def seed_history(root, config, days):
    history = History(root, config)
    now = int(time.time())
    base = dict.fromkeys(FIELDS, 42.0)
    for timestamp in range(now - days * 86400, now, 60):
        history.pending.append(
            (timestamp, *(base[k] if k in history.fields else None for k in FIELDS))
        )
        if len(history.pending) == 32 and not history.flush(now):
            raise RuntimeError("Could not populate the temporary SQLite database")
    if not history.flush(now):
        raise RuntimeError("Could not populate the temporary SQLite database")
    return now


def seed_capacity(root, config):
    history = History(root, config)
    now = int(time.time()) - 1
    columns = len(FIELDS)
    history.sample(dict.fromkeys(FIELDS, 42.125) | {"time": now}, 0)
    with closing(history.connection()) as db, db:
        db.execute(f"PRAGMA max_page_count={MAX_PAGES}")
        db.execute(
            "INSERT INTO samples VALUES(?,?,?,?,?,?,?,?)",
            (now - 31 * 86400, *(42.125 for _ in FIELDS)),
        )
        offset = 1
        while db.execute("PRAGMA page_count").fetchone()[0] < MAX_PAGES - 12:
            batch = range(offset, offset + 128)
            db.executemany(
                "INSERT INTO samples VALUES(?,?,?,?,?,?,?,?)",
                ((now - 20 * i, *(i / (7 + j) for j in range(columns))) for i in batch),
            )
            offset += len(batch)
    return now + 1, now - 20 * (offset - 1)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--seconds", type=int, default=65)
    seed = parser.add_mutually_exclusive_group()
    seed.add_argument("--seed-days", type=int, default=0, choices=range(8))
    seed.add_argument("--near-capacity", action="store_true")
    parser.add_argument("--verify-shutdown", action="store_true")
    args = parser.parse_args()
    if args.seconds < 65:
        parser.error("Use at least 65 seconds to observe a committed batch.")

    with tempfile.TemporaryDirectory(prefix="pitakt-history-") as directory:
        root = Path(directory)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        password = secrets.token_urlsafe(24)
        cfg = Config.create(root, "smoke-test", password)
        cfg.data["port"] = port
        cfg.data["history"].update(enabled=True, interval=10)
        if args.near_capacity:
            cfg.data["history"].update(days=30, fields=list(FIELDS))
        save(cfg.file, cfg.data)
        if args.near_capacity:
            seeded_until, oldest = seed_capacity(root, cfg.data["history"])
        elif args.seed_days:
            seeded_until = seed_history(root, cfg.data["history"], args.seed_days)
        else:
            seeded_until = int(time.time())
        opener = build_opener(HTTPCookieProcessor(CookieJar()))
        url = f"http://127.0.0.1:{port}/api/"

        def get(endpoint):
            with opener.open(url + endpoint, timeout=5) as response:
                return json.load(response)

        def db_stats():
            path = root / "history.sqlite"
            with closing(sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)) as db:
                total, earliest = db.execute(
                    "SELECT COUNT(*), MIN(ts) FROM samples"
                ).fetchone()
                points = db.execute(
                    "SELECT COUNT(*) FROM samples WHERE ts >= ?",
                    (seeded_until,),
                ).fetchone()[0]
            return total, earliest, points, path.stat().st_size

        env = os.environ | {"PYTHONPATH": str(Path(__file__).resolve().parents[1])}
        child = subprocess.Popen(
            [sys.executable, "-m", "pitakt", "--data-dir", directory, "serve"],
            cwd=directory,
            env=env,
        )
        try:
            login = Request(
                url + "login",
                json.dumps({"username": "smoke-test", "password": password}).encode(),
                {"Content-Type": "application/json", "X-PiTakt": "1"},
            )
            for _ in range(50):
                if child.poll() is not None:
                    raise RuntimeError("PiTakt exited during startup")
                try:
                    with opener.open(login, timeout=5):
                        break
                except URLError:
                    time.sleep(0.1)
            else:
                raise RuntimeError("PiTakt did not become ready")

            start = time.monotonic()
            next_poll = start
            peak_rss = peak_swap = 0
            long_points = 0
            while time.monotonic() - start < args.seconds:
                if time.monotonic() >= next_poll:
                    get("live")
                    get("history?range=1h")
                    if args.seed_days or args.near_capacity:
                        window = "30d" if args.near_capacity else "7d"
                        long_points = len(get("history?range=" + window)["rows"])
                        assert 0 < long_points <= MAX_POINTS
                    next_poll += 5
                rss, swap = proc_memory(child.pid)
                peak_rss = max(peak_rss, rss)
                peak_swap = max(peak_swap, swap)
                time.sleep(0.25)

            total, earliest, points, db_size = db_stats()
            assert points >= 6, f"Expected a committed batch, got {points} points"
            if args.near_capacity:
                assert earliest > oldest, (
                    "Expected capacity pruning to remove the oldest rows"
                )
                assert db_size <= 4096 * MAX_PAGES
            child.terminate()
            assert child.wait(timeout=10) == 0, "PiTakt did not stop cleanly"
            if args.verify_shutdown:
                assert db_stats()[2] > points, (
                    "Normal shutdown did not commit pending rows"
                )
            assert peak_rss < 30 * 1024, f"Peak RSS {peak_rss / 1024:.2f} MiB"
            assert peak_swap == 0, f"PiTakt swapped {peak_swap} KiB"
            print(
                f"{args.seconds} s: {peak_rss / 1024:.2f} MiB peak RSS, {peak_swap} KiB swap, "
                f"{points} new rows, {total} total rows, {long_points} long-range points, "
                f"{db_size} bytes on disk"
            )
        finally:
            if child.poll() is None:
                child.terminate()
                child.wait(timeout=10)


if __name__ == "__main__":
    main()

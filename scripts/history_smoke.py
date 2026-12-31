"""Check the resource budget of an isolated PiTakt instance on Linux."""

import argparse
import json
import os
import secrets
import socket
import sqlite3
import ssl
import subprocess
import sys
import tempfile
import time
from contextlib import ExitStack, closing, contextmanager
from http.cookiejar import CookieJar
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from threading import Event, Thread
from urllib.error import URLError
from urllib.request import HTTPCookieProcessor, Request, build_opener

from pitakt.config import FIELDS, Config, save
from pitakt.history import MAX_PAGES, MAX_POINTS, History
from pitakt.linux_metrics import CLOCK_TICKS, parse_task_stat
from pitakt.ntfy import TEST_MESSAGE


@contextmanager
def local_ntfy(
    tls_dir=None, token="", alarm_received=None, alert_tests=None, webhook_tests=None
):
    received = Event()

    class Receiver(BaseHTTPRequestHandler):
        def do_PUT(self):
            if (
                self.path != "/webhook"
                or self.headers.get("Content-Type") != "application/json"
                or webhook_tests is None
            ):
                self.send_error(400)
                return
            webhook_tests.append(
                json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            )
            self.send_response(204)
            self.end_headers()

        def do_POST(self):
            body = self.rfile.read(int(self.headers["Content-Length"]))
            if self.path != "/test" or (
                token and self.headers.get("Authorization") != "Bearer " + token
            ):
                self.send_error(400)
                return
            if body == TEST_MESSAGE:
                received.set()
            elif alert_tests is not None and body.startswith(b"[TEST] PiTakt: "):
                alert_tests.append(body)
            elif alarm_received is not None and (
                body == b"PiTakt: Memory utilization alert."
                or body.startswith(b"PiTakt: Memory utilization alert. Current value: ")
            ):
                alarm_received.set()
            else:
                self.send_error(400)
                return
            self.send_response(204)
            self.end_headers()

        def log_message(self, *_):
            pass

    with HTTPServer(("127.0.0.1", 0), Receiver) as server:
        if tls_dir is not None:
            cert, key = tls_dir / "ntfy-test.pem", tls_dir / "ntfy-test.key"
            subprocess.run(
                [
                    "openssl",
                    "req",
                    "-x509",
                    "-newkey",
                    "rsa:2048",
                    "-nodes",
                    "-days",
                    "1",
                    "-subj",
                    "/CN=localhost",
                    "-addext",
                    "subjectAltName=IP:127.0.0.1",
                    "-keyout",
                    str(key),
                    "-out",
                    str(cert),
                ],
                check=True,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            server_tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            server_tls.load_cert_chain(cert, key)
            server.socket = server_tls.wrap_socket(server.socket, server_side=True)
            fingerprint = subprocess.check_output(
                ["openssl", "x509", "-in", str(cert), "-subject_hash", "-noout"],
                text=True,
            ).strip()
            (tls_dir / (fingerprint + ".0")).symlink_to(cert.name)
        worker = Thread(target=server.serve_forever)
        worker.start()
        try:
            yield server.server_port, received
        finally:
            server.shutdown()
            worker.join()


def proc_memory(pid):
    fields = {}
    for line in Path(f"/proc/{pid}/status").read_text().splitlines():
        key, value = line.split(":", 1)
        if key in {"VmHWM", "VmSwap"}:
            fields[key] = int(value.split()[0])
    return fields["VmHWM"], fields["VmSwap"]


def enforce_budget(peak_rss, peak_swap, max_rss_mib):
    if peak_rss > max_rss_mib * 1024 or peak_swap:
        raise SystemExit(
            f"Resource budget exceeded: {peak_rss} KiB peak RSS / {peak_swap} KiB swap "
            f"(limit {max_rss_mib * 1024} KiB RSS / 0 KiB swap)"
        )


def proc_cpu_ticks(pid):
    task = parse_task_stat(Path(f"/proc/{pid}/stat").read_text())
    if task is None:
        raise RuntimeError("Could not read PiTakt CPU ticks")
    return task[1]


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
    parser.add_argument("--sample-interval", type=int, default=5)
    parser.add_argument("--record-interval", type=int, default=10)
    parser.add_argument(
        "--dashboard-load",
        action="store_true",
        help="Poll live data at the sample rate plus archived cores and a process page.",
    )
    parser.add_argument(
        "--repeat-ntfy",
        action="store_true",
        help="Repeat the ntfy test every 35 seconds.",
    )
    parser.add_argument(
        "--native-bin", type=Path, help="Run the compiled backend instead of Python."
    )
    parser.add_argument(
        "--max-rss-mib", type=int, default=20, help="Maximum process RSS in MiB."
    )
    seed = parser.add_mutually_exclusive_group()
    seed.add_argument("--seed-days", type=int, default=0, choices=range(8))
    seed.add_argument("--near-capacity", action="store_true")
    seed.add_argument(
        "--live-only",
        action="store_true",
        help="Measure the dashboard with history and ntfy off.",
    )
    parser.add_argument("--verify-shutdown", action="store_true")
    parser.add_argument(
        "--all-modules",
        action="store_true",
        help="Include threads and a systemd service.",
    )
    parser.add_argument(
        "--ntfy", action="store_true", help="Send one test to a local receiver."
    )
    parser.add_argument(
        "--ntfy-tls",
        action="store_true",
        help="Use verified HTTPS and a temporary token.",
    )
    parser.add_argument(
        "--automatic",
        action="store_true",
        help="Trigger a real RAM rule against the local receiver.",
    )
    args = parser.parse_args()
    if args.ntfy_tls or args.automatic:
        args.ntfy = True
    if args.repeat_ntfy and not args.ntfy:
        parser.error("--repeat-ntfy requires an ntfy receiver.")
    if args.max_rss_mib <= 0:
        parser.error("The RSS limit must be positive.")
    if args.live_only and (args.ntfy or args.verify_shutdown):
        parser.error("--live-only cannot test ntfy or flush pending history.")
    minimum = 5 if args.live_only else 65
    if args.seconds < minimum:
        parser.error(f"Use at least {minimum} seconds for the selected workload.")

    with ExitStack() as stack:
        directory = stack.enter_context(
            tempfile.TemporaryDirectory(prefix="pitakt-history-")
        )
        root = Path(directory)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        password = secrets.token_urlsafe(24)
        cfg = Config.create(root, "smoke-test", password)
        cfg.data["port"] = port
        cfg.data["interval"] = args.sample_interval
        if args.all_modules:
            cfg.data["modules"]["threads"] = True
            cfg.data["services"] = ["systemd-journald.service"]
        cfg.data["history"].update(
            enabled=not args.live_only, interval=args.record_interval
        )
        if args.near_capacity:
            cfg.data["history"].update(days=30, fields=list(FIELDS))
        if args.ntfy:
            scheme = "https" if args.ntfy_tls else "http"
            token = "tk_" + secrets.token_urlsafe(24) if args.ntfy_tls else ""
            alarm_received = Event() if args.automatic else None
            trust = root / "trust" if args.ntfy_tls else None
            if trust is not None:
                trust.mkdir(mode=0o700)
            notify_port, delivered = stack.enter_context(
                local_ntfy(trust, token, alarm_received)
            )
            cfg.data["ntfy"].update(
                enabled=True,
                automatic=args.automatic,
                server=f"{scheme}://127.0.0.1:{notify_port}",
                topic="test",
            )
            if args.automatic:
                for key, rule in cfg.data["rules"].items():
                    rule["enabled"] = key == "ram"
                cfg.data["rules"]["ram"].update(threshold=1, hysteresis=0)
            if token:
                cfg.credentials(token=token)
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
        if args.ntfy_tls:
            env.pop("SSL_CERT_FILE", None)
            env["SSL_CERT_DIR"] = str(trust)
        if args.native_bin:
            env["PITAKT_RESOURCE_DIAGNOSTICS"] = "1"
            assets = Path(__file__).resolve().parents[1] / "pitakt" / "static"
            command = [
                str(args.native_bin.resolve()),
                "--data-dir",
                directory,
                "--assets-dir",
                str(assets),
            ]
        else:
            command = [sys.executable, "-m", "pitakt", "--data-dir", directory, "serve"]
        child = subprocess.Popen(
            command,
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

            def send_test():
                delivered.clear()
                test = Request(
                    url + "ntfy/test",
                    b"{}",
                    {"Content-Type": "application/json", "X-PiTakt": "1"},
                )
                with opener.open(test, timeout=5) as response:
                    assert response.status == 202
                assert delivered.wait(5), (
                    "The local receiver did not get the test notification"
                )

            start = time.monotonic()
            start_cpu = proc_cpu_ticks(child.pid)
            next_ntfy = start + 35
            test_count = 0
            if args.ntfy:
                send_test()
                test_count += 1
            next_poll = start
            next_archive = start
            peak_rss = peak_swap = 0
            long_points = live_cores = recorded_cores = 0
            while time.monotonic() - start < args.seconds:
                if args.repeat_ntfy and time.monotonic() >= next_ntfy:
                    send_test()
                    next_ntfy += 35
                    test_count += 1
                if time.monotonic() >= next_poll:
                    live = get("live")["data"]
                    live_cores = max(live_cores, len(live.get("cores", ())))
                    if args.all_modules:
                        assert live["top"]["threads"]
                        assert live["services"]["systemd-journald.service"] == "active"
                    next_poll += args.sample_interval if args.dashboard_load else 5
                if time.monotonic() >= next_archive:
                    suffix = "&cores=1&services=1" if args.dashboard_load else ""
                    history = get("history?range=1h" + suffix)
                    assert history["enabled"] == (not args.live_only)
                    if args.dashboard_load:
                        assert get("processes?page=1&sort=cpu")["rows"]
                        recorded_cores = max(
                            recorded_cores,
                            max(
                                (len(row[1]) for row in history.get("cores", ())),
                                default=0,
                            ),
                        )
                    if args.seed_days or args.near_capacity:
                        window = "30d" if args.near_capacity else "7d"
                        long_points = len(
                            get("history?range=" + window + suffix)["rows"]
                        )
                        assert 0 < long_points <= MAX_POINTS
                    next_archive += 5
                rss, swap = proc_memory(child.pid)
                peak_rss = max(peak_rss, rss)
                peak_swap = max(peak_swap, swap)
                time.sleep(0.25)

            elapsed = time.monotonic() - start
            cpu_seconds = (proc_cpu_ticks(child.pid) - start_cpu) / CLOCK_TICKS
            if args.live_only:
                assert not (root / "history.sqlite").exists()
                total = points = db_size = 0
            else:
                total, earliest, points, db_size = db_stats()
                assert points >= 6, f"Expected a committed batch, got {points} points"
            if args.ntfy:
                assert get("live")["ntfy_test"] == "sent"
            if args.automatic:
                assert alarm_received.is_set(), (
                    "The local receiver did not get the automatic RAM alert"
                )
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
            print(
                f"{args.seconds} s: {peak_rss / 1024:.2f} MiB peak RSS, {peak_swap} KiB swap, "
                f"{100 * cpu_seconds / elapsed:.2f}% CPU (one logical CPU = 100%), "
                f"{live_cores} live and {recorded_cores} recorded cores, "
                f"{points} new rows, {total} total rows, {long_points} long-range points, "
                f"{db_size} bytes on disk, {test_count} delivered test notifications"
            )
            enforce_budget(peak_rss, peak_swap, args.max_rss_mib)
        finally:
            if child.poll() is None:
                child.terminate()
                child.wait(timeout=10)


if __name__ == "__main__":
    main()

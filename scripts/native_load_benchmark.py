"""Build or run the isolated native PiTakt combined-load benchmark on Linux."""

import argparse
import collections
import http.client
import json
import os
import platform
import random
import secrets
import socket
import sqlite3
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import tomllib
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
from datetime import datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
RULES = {
    "cpu": 80,
    "temperature": 70,
    "critical": 85,
    "ram": 80,
    "swap": 80,
    "disk": 80,
    "voltage": 1,
    "throttle": 1,
}
UNITS = [
    "user:pitakt-native.service",
    *(f"benchmark-{i:02}.service" for i in range(1, 16)),
]
FIELDS = [
    "cpu",
    "temperature",
    "ram",
    "swap",
    "disk",
    "download",
    "upload",
    "gpu",
    "gram",
]
SYNTHETIC_READING = """
// Benchmark-only inputs. The real sampler runs first on every iteration.
func benchmarkReading(current *reading, units []string) {
    high := current.now.Unix()/8%2 == 0
    usage, temp := 12.0, 52.0
    if high { usage, temp = 94, 92 }
    for _, key := range []string{"cpu", "ram", "disk", "swap"} {
        current.values[key] = fp(usage)
        current.body[key] = usage
    }
    current.values["temperature"], current.body["temperature"] = fp(temp), temp
    current.body["swap_total"] = uint64(1)
    current.body["voltage"], current.body["throttle"] = high, high
    current.values["gpu"], current.values["gram"] = fp(usage), fp(24*1024*1024)
    current.body["gpu"], current.body["gram"], current.body["gram_total"] = usage, 24*1024*1024, 64*1024*1024
    if current.serviceSamples == nil { current.serviceSamples = make(map[string]serviceSample, len(units)) }
    for i, unit := range units {
        current.serviceSamples[unit] = serviceSample{CPU:fp(usage/float64(20+i)), RAM:fp(float64(2+i)*1024*1024),
            GPU:fp(usage/float64(20+i)), GRAM:fp(float64(i+1)*128*1024)}
    }
    current.body["service_metrics"] = current.serviceSamples
}
"""


def build(output, arch):
    source = ROOT / "native/main.go"
    text = source.read_text()
    hook = "current := sampler.sample(active, app.dashboardActive(time.Now(), active.Interval))"
    assert text.count(hook) == 1
    with tempfile.TemporaryDirectory(prefix="pitakt-bench-build-") as directory:
        overlay = Path(directory)
        main = overlay / "main.go"
        main.write_text(
            text.replace(hook, hook + "\nbenchmarkReading(&current, active.Services)")
            + SYNTHETIC_READING
        )
        config = overlay / "overlay.json"
        config.write_text(json.dumps({"Replace": {str(source): str(main)}}))
        subprocess.run(
            [
                "go",
                "build",
                "-overlay",
                str(config),
                "-trimpath",
                "-ldflags=-s -w",
                "-o",
                str(output),
                ".",
            ],
            cwd=source.parent,
            env=os.environ | {"CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": arch},
            check=True,
        )


def free_port():
    with socket.socket() as sock:
        sock.bind(("0.0.0.0", 0))
        return sock.getsockname()[1]


def configuration(profile, receiver_url, token, history_enabled, automatic):
    path = profile / "config.toml"
    path.write_text(
        path.read_text().split("[history]")[0]
        + f"""
interval = 1
show_gpu = true
show_gram = true
top = 10
services = {json.dumps(UNITS)}

[modules]
processes = true
threads = true
services = true
network = true
firmware = true

[history]
enabled = {str(history_enabled).lower()}
cores = true
interval = 5
days = 30
fields = {json.dumps(FIELDS)}

[ntfy]
enabled = true
automatic = {str(automatic).lower()}
recovery = true
server = "{receiver_url}"
topic = "benchmark"
retries = 0
"""
        + "".join(
            f"\n[rules.{key}]\nenabled = true\nthreshold = {limit}\nduration = 0\ncooldown = 0\n"
            for key, limit in RULES.items()
        )
    )
    credentials = profile / "credentials.toml"
    credentials.write_text(
        credentials.read_text().replace('token = ""', f'token = "{token}"')
    )
    webhook = profile / "webhook-settings.json"
    webhook.write_text(
        json.dumps(
            {
                "enabled": True,
                "url": receiver_url + "/webhook",
                "method": "PUT",
                "retries": 0,
                "token": token,
            }
        )
    )
    webhook.chmod(0o600)


def populate(database, cores):
    generator = random.Random(23)
    end = int(time.time()) - 90
    start = end - 29 * 86400
    times = list(range(end - 3600, end, 10))
    times += generator.sample(range(start, end - 3600), 16000)
    with sqlite3.connect(database) as db:
        db.execute("PRAGMA max_page_count=2048")
        for index, timestamp in enumerate(times):
            values = [round(generator.uniform(0, 95), 3) for _ in range(7)]
            values[1] += 25
            db.execute(
                "INSERT INTO samples VALUES(?,?,?,?,?,?,?,?)", (timestamp, *values)
            )
            db.execute(
                "INSERT INTO core_samples VALUES(?,?)",
                (
                    timestamp,
                    json.dumps(
                        [
                            round(values[i % len(values)], 1)
                            for i in range(min(cores, 128))
                        ]
                    ).encode(),
                ),
            )
            db.execute(
                "INSERT INTO gpu_samples VALUES(?,?,?)",
                (timestamp, values[0], int(values[2] * 2**20)),
            )
            db.execute(
                "INSERT INTO cpu_frequency VALUES(?,?)",
                (timestamp, 600 + 1200 * (index % 2)),
            )
            db.execute(
                "INSERT INTO service_cpu_capacity VALUES(?,?)", (timestamp, cores)
            )
            db.executemany(
                "INSERT INTO service_samples VALUES(?,?,?,?,?,?)",
                (
                    (timestamp, unit, value, (i + 1) * 2**20, value, (i + 1) * 2**18)
                    for i, (unit, value) in enumerate(
                        zip(
                            UNITS, (generator.random() * 15 for _ in UNITS), strict=True
                        )
                    )
                ),
            )
            if (
                index % 20 == 0
                and db.execute("PRAGMA page_count").fetchone()[0] >= 1990
            ):
                break
        db.executemany(
            "INSERT INTO throttle_events VALUES(?,?)",
            ((timestamp, i % 2) for i, timestamp in enumerate(range(start, end, 1800))),
        )
        pages = db.execute("PRAGMA page_count").fetchone()[0]
        counts = {
            table: db.execute("SELECT COUNT(*) FROM " + table).fetchone()[0]
            for table in (
                "samples",
                "core_samples",
                "gpu_samples",
                "cpu_frequency",
                "throttle_events",
                "service_samples",
            )
        }
        return {
            "pages": pages,
            "bytes": pages * db.execute("PRAGMA page_size").fetchone()[0],
            "rows": counts,
        }


def process_sample(pid):
    proc = Path("/proc") / str(pid)
    stats = (proc / "stat").read_text().rsplit(")", 1)[1].split()
    status = dict(
        line.split(":", 1) for line in (proc / "status").read_text().splitlines()
    )
    io = dict(line.split(":", 1) for line in (proc / "io").read_text().splitlines())
    result = {key: int(status[key].split()[0]) for key in ("VmRSS", "VmHWM", "VmSwap")}
    result["cpu_ticks"] = sum(int(stats[i]) for i in (11, 12, 13, 14))
    result["process_cpu_ticks"] = int(stats[11]) + int(stats[12])
    result["write_bytes"] = int(io["write_bytes"])
    return result


def system_parameters():
    model = Path("/proc/device-tree/model")
    temperature = Path("/sys/class/thermal/thermal_zone0/temp")
    memory = dict(
        line.split(":", 1) for line in Path("/proc/meminfo").read_text().splitlines()
    )
    return {
        "model": model.read_bytes().strip(b"\0").decode()
        if model.exists()
        else platform.machine(),
        "os": next(
            line.split("=", 1)[1].strip('"')
            for line in Path("/etc/os-release").read_text().splitlines()
            if line.startswith("PRETTY_NAME=")
        ),
        "kernel": platform.release(),
        "architecture": platform.machine(),
        "logical_cpus": len(os.sched_getaffinity(0)),
        "ram_kib": int(memory["MemTotal"].split()[0]),
        "system_swap_kib": int(memory["SwapTotal"].split()[0]),
        "temperature_c": int(temperature.read_text()) / 1000
        if temperature.exists()
        else None,
    }


def run(args):
    password, token = secrets.token_urlsafe(24), secrets.token_urlsafe(24)
    deliveries = collections.Counter()
    webhook_latency = []
    delivery_lock = threading.Lock()

    class Receiver(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def receive(self):
            body = self.rfile.read(int(self.headers["Content-Length"]))
            if self.headers.get("Authorization") != "Bearer " + token:
                self.send_error(401)
                return
            if self.command == "PUT" and self.path == "/webhook":
                event = json.loads(body)
                key = "webhook_" + ("test" if event["test"] else event["state"])
                with delivery_lock:
                    deliveries[key] += 1
                    if not event["test"]:
                        deliveries["webhook_rule_" + event["rule"]] += 1
                        latency = (
                            time.time()
                            - datetime.fromisoformat(event["timestamp"]).timestamp()
                        )
                        webhook_latency.append(latency)
            elif self.command == "POST" and self.path == "/benchmark":
                key = "ntfy_recovered" if b" cleared." in body else "ntfy_triggered"
                if body.startswith(b"[TEST]") or b"test notification" in body:
                    key = "ntfy_test"
                with delivery_lock:
                    deliveries[key] += 1
            else:
                self.send_error(404)
                return
            self.send_response(204)
            self.end_headers()

        do_POST = do_PUT = receive

        def log_message(self, *_):
            pass

    with (
        tempfile.TemporaryDirectory(prefix="pitakt-native-load-") as directory,
        ThreadingHTTPServer(("127.0.0.1", 0), Receiver) as receiver,
    ):
        root = Path(directory)
        cert, key = root / "receiver.pem", root / "receiver.key"
        subprocess.run(
            [
                "openssl",
                "req",
                "-x509",
                "-newkey",
                "ec",
                "-pkeyopt",
                "ec_paramgen_curve:prime256v1",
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
            capture_output=True,
        )
        inbound = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        inbound.load_cert_chain(cert, key)
        receiver.socket = inbound.wrap_socket(receiver.socket, server_side=True)
        receiver_thread = threading.Thread(target=receiver.serve_forever, daemon=True)
        receiver_thread.start()
        try:
            return measure(
                args,
                root,
                cert,
                receiver.server_port,
                password,
                token,
                deliveries,
                delivery_lock,
                webhook_latency,
            )
        finally:
            receiver.shutdown()
            receiver_thread.join()


def measure(
    args, root, cert, receiver_port, password, token, deliveries, lock, webhook_latency
):
    profile, http_port, https_port = root / "profile", free_port(), free_port()
    while http_port == https_port:
        https_port = free_port()
    executable = str(args.binary.resolve())
    subprocess.run(
        [
            executable,
            "init",
            "--data-dir",
            str(profile),
            "--port",
            str(http_port),
            "--lan-host",
            args.lan_ip,
            "--lan-tls-port",
            str(https_port),
            "--username",
            "benchmark",
            "--password-stdin",
        ],
        input=password,
        text=True,
        capture_output=True,
        check=True,
    )
    configuration(
        profile,
        f"https://127.0.0.1:{receiver_port}",
        token,
        not args.alerts_only,
        not args.mute_alerts,
    )
    assert tomllib.loads((profile / "credentials.toml").read_text())["token"] == token
    command = [
        executable,
        "serve",
        "--data-dir",
        str(profile),
        "--assets-dir",
        str(args.assets.resolve()),
    ]
    env = os.environ | {"SSL_CERT_FILE": str(cert)}
    client_tls = ssl.create_default_context(
        cadata=ssl.DER_cert_to_PEM_cert((profile / "lan-ca.cer").read_bytes())
    )

    def connect():
        return http.client.HTTPSConnection(
            args.lan_ip, https_port, timeout=70, context=client_tls
        )

    def start_server():
        child = subprocess.Popen(command, env=env)
        for _ in range(50):
            try:
                with closing(connect()) as connection:
                    connection.request("GET", "/monitor")
                    with connection.getresponse() as response:
                        if response.status == 200 and b"PiTakt" in response.read():
                            return child
            except OSError:
                if child.poll() is not None:
                    break
                time.sleep(0.1)
        stop_server(child)
        raise RuntimeError("benchmark HTTPS server did not start")

    def stop_server(child):
        if child.poll() is None:
            child.terminate()
        if child.wait(timeout=12) != 0:
            raise RuntimeError("benchmark server exited with an error")

    parameters = system_parameters()
    database = profile / "history.sqlite"
    seeded = None
    if not args.alerts_only:
        stop_server(start_server())
        seeded = populate(database, os.cpu_count())
    print(json.dumps({"system": parameters, "seeded": seeded}), flush=True)
    child = start_server()
    stats = collections.Counter()
    contenders = []
    try:
        with closing(connect()) as connection:
            connection.request(
                "POST",
                "/api/login",
                json.dumps(
                    {"username": "benchmark", "password": password, "remember": "on"}
                ),
                {"Content-Type": "application/json", "X-PiTakt": "1"},
            )
            reply = connection.getresponse()
            assert reply.status == 200 and json.loads(reply.read())["ok"]
            cookie = reply.getheader("Set-Cookie").split(";", 1)[0]
        headers = {"Cookie": cookie}
        history_tags = {}
        contenders = [
            subprocess.Popen([sys.executable, "-c", "while True: pass"])
            for _ in range(args.contenders)
        ]
        contender_before = [
            process_sample(p.pid)["process_cpu_ticks"] for p in contenders
        ]
        before = process_sample(child.pid)
        start = time.monotonic()
        end = start + args.seconds

        def fetch(connection, path, key, stream=False):
            t = time.monotonic()
            request_headers = headers.copy()
            if key == "history" and path in history_tags:
                request_headers["If-None-Match"] = history_tags[path]
            connection.request("GET", path, headers=request_headers)
            with connection.getresponse() as response:
                if key == "history" and response.status == 304:
                    response.read()
                    stats["history_reused"] += 1
                    stats["history_reused_total_ms"] += (time.monotonic() - t) * 1000
                    return
                if response.status != 200:
                    response.read()
                    stats[key + "_http_" + str(response.status)] += 1
                    return
                if stream:
                    size = sum(map(len, iter(lambda: response.read(65536), b"")))
                    stats["exported_bytes"] += size
                else:
                    data = json.loads(response.read())
                    if key == "history":
                        assert {
                            "cores",
                            "services",
                            "performance",
                            "rows",
                        } <= data.keys()
                        if tag := response.getheader("ETag"):
                            history_tags[path] = tag
                    elif key == "live":
                        assert (args.mute_alerts or data["alert_delivery"]) and len(
                            data["data"]["service_metrics"]
                        ) == len(UNITS)
                latency = (time.monotonic() - t) * 1000
            stats[key] += 1
            stats[key + "_total_ms"] += latency
            stats[key + "_max_ms"] = max(stats[key + "_max_ms"], latency)

        def poll_live():
            with closing(connect()) as connection:
                due = start
                while time.monotonic() < end:
                    fetch(connection, "/api/live", "live")
                    if not args.alerts_only:
                        fetch(connection, "/api/processes?page=1&sort=cpu", "processes")
                    due += 1
                    time.sleep(max(0, min(due, end) - time.monotonic()))

        def poll_history():
            if args.alerts_only:
                return
            ranges = ("1h", "24h", "7d", "30d")
            with closing(connect()) as connection:
                due = start
                next_export = start + 10
                index = 0
                while time.monotonic() < end:
                    fetch(
                        connection,
                        f"/api/history?range={ranges[index % 4]}&cores=1&services=1&performance=1",
                        "history",
                    )
                    if index % 5 == 0:
                        fetch(connection, "/api/history/extrema", "extrema")
                    if next_export <= time.monotonic() < end - 10:
                        fetch(connection, "/api/history/export", "export", stream=True)
                        next_export += 30
                    index += 1
                    due = max(due + 2, time.monotonic())
                    time.sleep(max(0, min(due, end) - time.monotonic()))

        swap, checkpoints = 0, []
        with ThreadPoolExecutor(max_workers=2) as pool:
            live, history = pool.submit(poll_live), pool.submit(poll_history)
            next_checkpoint = start + 30
            while time.monotonic() < end:
                sample = process_sample(child.pid)
                swap = max(swap, sample["VmSwap"])
                if time.monotonic() >= next_checkpoint:
                    elapsed = time.monotonic() - start
                    checkpoint = {
                        "seconds": round(elapsed, 1),
                        "peak_rss_kib": sample["VmHWM"],
                        "swap_kib": swap,
                        "mean_cpu_percent_one_core": round(
                            100
                            * (
                                sample["process_cpu_ticks"]
                                - before["process_cpu_ticks"]
                            )
                            / os.sysconf("SC_CLK_TCK")
                            / elapsed,
                            2,
                        ),
                    }
                    checkpoints.append(checkpoint)
                    print(json.dumps(checkpoint), flush=True)
                    next_checkpoint += 30
                if live.done():
                    live.result()
                if history.done():
                    history.result()
                time.sleep(min(0.25, max(0, end - time.monotonic())))
            live.result()
            history.result()
        elapsed = time.monotonic() - start
        after = process_sample(child.pid)
        busy_ticks = sum(
            process_sample(p.pid)["process_cpu_ticks"] - before_ticks
            for p, before_ticks in zip(contenders, contender_before, strict=True)
        )
        cpu = (
            100
            * (after["process_cpu_ticks"] - before["process_cpu_ticks"])
            / os.sysconf("SC_CLK_TCK")
            / elapsed
        )
        total_cpu = (
            100
            * (after["cpu_ticks"] - before["cpu_ticks"])
            / os.sysconf("SC_CLK_TCK")
            / elapsed
        )
        with lock:
            delivered = dict(deliveries)
            delays = sorted(webhook_latency)
        result = {
            "duration_seconds": round(elapsed, 2),
            "system": parameters,
            "seeded": seeded,
            "alerts_only": args.alerts_only,
            "mute_alerts": args.mute_alerts,
            "contenders": args.contenders,
            "contender_cpu_percent_one_core": round(
                100 * busy_ticks / os.sysconf("SC_CLK_TCK") / elapsed, 2
            ),
            "peak_rss_kib": after["VmHWM"],
            "swap_kib": max(swap, after["VmSwap"]),
            "within_memory_target": after["VmHWM"] <= 20 * 1024
            and max(swap, after["VmSwap"]) == 0,
            "mean_cpu_percent_one_core": round(cpu, 2),
            "mean_cpu_percent_including_helpers": round(total_cpu, 2),
            "write_kib": (after["write_bytes"] - before["write_bytes"]) // 1024,
            "end_temperature_c": system_parameters()["temperature_c"],
            "requests": dict(stats),
            "deliveries": delivered,
            "webhook_latency_p95_seconds": round(
                delays[int(0.95 * (len(delays) - 1))], 3
            )
            if delays
            else None,
            "webhook_latency_max_seconds": round(delays[-1], 3) if delays else None,
            "checkpoints": checkpoints,
        }
    finally:
        for contender in contenders:
            contender.terminate()
        for contender in contenders:
            contender.wait(timeout=5)
        stop_server(child)
    if not args.alerts_only:
        with sqlite3.connect(database) as db:
            result["sqlite_integrity"] = db.execute("PRAGMA quick_check").fetchone()[0]
            result["recorded_during_test"] = db.execute(
                "SELECT COUNT(*) FROM samples WHERE ts >= ?",
                (int(time.time() - result["duration_seconds"]),),
            ).fetchone()[0]
    args.output.write_text(json.dumps(result, indent=2) + "\n")
    print(json.dumps(result), flush=True)
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    cli = parser.add_subparsers(dest="action", required=True)
    build_args = cli.add_parser("build")
    build_args.add_argument("--arch", choices=("arm64", "amd64"), required=True)
    build_args.add_argument("--output", type=Path, required=True)
    run_args = cli.add_parser("run")
    run_args.add_argument("--binary", type=Path, required=True)
    run_args.add_argument("--assets", type=Path, required=True)
    run_args.add_argument("--lan-ip", required=True)
    run_args.add_argument("--seconds", type=int, default=300)
    run_args.add_argument(
        "--alerts-only",
        action="store_true",
        help="Exercise sampling, live reads and delivery without SQLite.",
    )
    run_args.add_argument(
        "--mute-alerts",
        action="store_true",
        help="Keep destinations configured but skip automatic alerts.",
    )
    run_args.add_argument(
        "--contenders",
        type=int,
        choices=range(5),
        default=0,
        help="Start competing CPU workers. Requires taskset binding to one logical CPU.",
    )
    run_args.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.action == "build":
        build(args.output, args.arch)
    else:
        if args.seconds <= 0:
            parser.error("--seconds must be positive")
        if args.contenders and len(os.sched_getaffinity(0)) != 1:
            parser.error(
                "--contenders requires binding the test to one CPU with taskset"
            )
        run(args)

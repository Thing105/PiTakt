"""Read local metrics without process arguments, environments or command lines."""

import heapq
import os
import platform
import shutil
import socket
import subprocess
import time

from . import linux_metrics as linux

MAX_TASK_COUNTERS = 4096


def firmware():
    try:
        output = subprocess.check_output(
            ["vcgencmd", "get_throttled"],
            timeout=1,
            stderr=subprocess.DEVNULL,
            text=True,
        )
        bits = int(output.strip().split("=")[1], 16)
        return bool(bits & 1), bool(bits & 4), bool(bits & 8)
    except (OSError, subprocess.SubprocessError, ValueError, IndexError):
        return None, None, None


def service_states(units):
    if not units:
        return {}
    try:
        result = subprocess.run(
            ["systemctl", "is-active", "--", *units],
            timeout=2,
            capture_output=True,
            text=True,
        )
        lines = result.stdout.splitlines()
        if len(lines) == len(units):
            return dict(zip(units, lines))
    except (OSError, subprocess.SubprocessError):
        pass
    return dict.fromkeys(units, "unknown")


def delta(current, previous, seconds):
    if previous is None or seconds <= 0 or current < previous:
        return None
    return (current - previous) / seconds


def task_directories(path):
    try:
        with os.scandir(path) as entries:
            for entry in entries:
                if entry.name.isascii() and entry.name.isdecimal():
                    yield entry.name
    except OSError:
        return


def rank(heap, count, score, ident, row):
    item = (score if score is not None else -1, ident, row)
    if len(heap) < count:
        heapq.heappush(heap, item)
    elif item[:2] > heap[0][:2]:
        heapq.heapreplace(heap, item)


class Tasks:
    def __init__(self):
        self.previous = {}
        self.last = None

    def sample(self, count, include_threads, logical_cpus):
        now = time.monotonic()
        seconds = now - self.last if self.last is not None else 0
        self.last = now
        current = {}
        cpu_rank, ram_rank, thread_rank = [], [], []
        processes = threads = 0

        def utilization(key, ticks):
            if len(current) < MAX_TASK_COUNTERS:
                current[key] = ticks
            rate = delta(ticks, self.previous.get(key), seconds)
            capacity = linux.CLOCK_TICKS * max(1, logical_cpus)
            return (
                round(min(100, rate * 100 / capacity), 1) if rate is not None else None
            )

        for pid_name in task_directories(linux.PROC):
            processes += 1
            base = linux.PROC / pid_name
            proc = linux.parse_task_stat(linux.read(base / "stat"))
            if proc is None:
                continue
            name, ticks, total, start, rss = proc
            threads += total
            if count == 0:
                continue
            pid = int(pid_name)
            key = (pid, start)
            cpu = utilization(key, ticks)
            row = dict(pid=pid, name=name, rss=rss, cpu=cpu)
            rank(cpu_rank, count, cpu, pid, row)
            rank(ram_rank, count, rss, pid, row)
            if include_threads:
                tasks = base / "task"
                for tid_name in task_directories(tasks):
                    thread = linux.parse_task_stat(
                        linux.read(tasks / tid_name / "stat")
                    )
                    if thread is None:
                        continue
                    _, thread_ticks, _, thread_start, _ = thread
                    tid = int(tid_name)
                    cpu = utilization((*key, tid, thread_start), thread_ticks)
                    rank(
                        thread_rank,
                        count,
                        cpu,
                        tid,
                        dict(pid=pid, tid=tid, name=name, cpu=cpu),
                    )

        self.previous = current
        return dict(
            processes=processes,
            threads=threads,
            top={
                "cpu": [r[2] for r in sorted(cpu_rank, reverse=True)],
                "ram": [r[2] for r in sorted(ram_rank, reverse=True)],
                "threads": [r[2] for r in sorted(thread_rank, reverse=True)],
            },
        )


class Collector:
    def __init__(self):
        try:
            system = platform.freedesktop_os_release()["PRETTY_NAME"]
        except (OSError, KeyError):
            system = platform.system()
        self.info = dict(
            host=socket.gethostname(),
            os=system,
            arch=platform.machine(),
            model=linux.read(linux.PROC / "device-tree/model")
            or linux.read(linux.SYS / "class/dmi/id/product_name")
            or platform.machine(),
        )
        self.has_firmware = bool(shutil.which("vcgencmd"))
        self.tasks = Tasks()
        self.network = {}
        self.cpu_times = {}
        self.last = None

    def interfaces(self, seconds):
        addresses = linux.interface_addresses()
        counters = linux.network_counters(linux.read(linux.PROC / "net/dev"))
        rows = []
        for name, (rx, tx) in counters.items():
            previous = self.network.get(name, (None, None))
            flags = linux.read(linux.SYS / "class/net" / name / "flags")
            rows.append(
                dict(
                    name=name,
                    up=bool(int(flags or "0", 16) & 1),
                    addresses=addresses.get(name, []),
                    rx=rx,
                    tx=tx,
                    download=delta(rx, previous[0], seconds),
                    upload=delta(tx, previous[1], seconds),
                )
            )
        self.network = counters
        return sorted(
            rows, key=lambda row: (row["up"], row["rx"] + row["tx"]), reverse=True
        )

    def sample(self, cfg):
        now = time.monotonic()
        seconds = now - self.last if self.last is not None else 0
        self.last = now
        cpu_times = linux.cpu_times((linux.PROC / "stat").read_text())
        usage = {
            name: linux.cpu_percent(ticks, self.cpu_times.get(name))
            for name, ticks in cpu_times.items()
        }
        self.cpu_times = cpu_times
        memory, swap_total, swap_used = linux.memory_values(
            (linux.PROC / "meminfo").read_text()
        )
        storage, disk = linux.disk_values(cfg["mount"])
        enabled = cfg["modules"]
        interfaces = self.interfaces(seconds) if enabled["network"] else []
        if not enabled["network"]:
            self.network = {}
        voltage, throttle, limit = (
            firmware() if self.has_firmware and enabled["firmware"] else (None,) * 3
        )
        cores = [value for name, value in usage.items() if name != "cpu"]
        tasks = self.tasks.sample(
            cfg["top"] if enabled["processes"] else 0, enabled["threads"], len(cores)
        )
        uptime = int(float((linux.PROC / "uptime").read_text().split()[0]))
        data = dict(
            **self.info,
            **tasks,
            time=int(time.time()),
            uptime=uptime,
            cpu=usage.get("cpu"),
            cores=cores,
            mhz=linux.frequency_mhz(),
            load=os.getloadavg(),
            temperature=linux.temperature(),
            voltage=voltage,
            throttle=throttle,
            limit=limit,
            ram=round(100 * memory["used"] / memory["total"], 1),
            memory=memory,
            swap=round(100 * swap_used / swap_total, 1) if swap_total else 0,
            swap_used=swap_used,
            swap_total=swap_total,
            disk=disk,
            storage=storage,
            network=interfaces,
            services=service_states(cfg["services"] if enabled["services"] else []),
        )
        for field in ("download", "upload"):
            rates = [row[field] for row in interfaces if row[field] is not None]
            data[field] = sum(rates) if rates else None
        return data

"""Read local metrics. No process arguments, environments or command lines."""

import heapq
import os
import platform
import shutil
import socket
import subprocess
import time
from pathlib import Path

import psutil


def read(path):
    try:
        return Path(path).read_text(errors="replace").strip("\x00\n ")
    except OSError:
        return ""


def temperature():
    for zone in Path("/sys/class/thermal").glob("thermal_zone*"):
        if read(zone / "type").lower() in {
            "cpu-thermal",
            "cpu_thermal",
            "x86_pkg_temp",
            "soc_thermal",
        }:
            try:
                return round(int(read(zone / "temp")) / 1000, 1)
            except ValueError:
                pass
    try:
        sensors = psutil.sensors_temperatures()
        for chip in ("cpu_thermal", "coretemp", "k10temp", "zenpower", "soc_thermal"):
            values = [
                s.current
                for s in sensors.get(chip, [])
                if s.current is not None and -50 < s.current < 180
            ]
            if values:
                return round(max(values), 1)
    except (OSError, AttributeError):
        pass
    return None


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


class Tasks:
    def __init__(self):
        self.previous = {}

    def sample(self, count, include_threads):
        current = {}
        processes = []
        threads = []
        total = 0

        def utilization(key, value):
            now = time.monotonic()
            current[key] = (value, now)
            old, start = self.previous.get(key, (None, now))
            rate = delta(value, old, now - start)
            return round(rate * 100, 1) if rate is not None else None

        for p in psutil.process_iter():
            try:
                with p.oneshot():
                    total += p.num_threads()
                    if not count:
                        continue
                    key = (p.pid, p.create_time())
                    times = p.cpu_times()
                    row = dict(
                        pid=p.pid,
                        name=p.name()[:64],
                        rss=p.memory_info().rss,
                        cpu=utilization(key, times.user + times.system),
                    )
                    processes.append(row)
                    if include_threads:
                        for t in p.threads():
                            threads.append(
                                dict(
                                    pid=p.pid,
                                    tid=t.id,
                                    name=row["name"],
                                    cpu=utilization(
                                        (*key, t.id), t.user_time + t.system_time
                                    ),
                                )
                            )
            except (psutil.Error, OSError):
                continue
        self.previous = current

        def top(rows, field):
            return heapq.nlargest(
                count, rows, key=lambda r: -1 if r[field] is None else r[field]
            )

        return dict(
            processes=len(psutil.pids()),
            threads=total,
            top={
                "cpu": top(processes, "cpu"),
                "ram": top(processes, "rss"),
                "threads": top(threads, "cpu"),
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
            model=read("/proc/device-tree/model")
            or read("/sys/class/dmi/id/product_name")
            or platform.machine(),
        )
        self.has_firmware = bool(shutil.which("vcgencmd"))
        self.tasks = Tasks()
        self.network = {}
        self.last = None

    def interfaces(self, seconds):
        addresses = psutil.net_if_addrs()
        stats = psutil.net_if_stats()
        counters = psutil.net_io_counters(pernic=True, nowrap=False) or {}
        rows = []
        for name, io in counters.items():
            if name == "lo":
                continue
            old = self.network.get(name)
            ips = [
                a.address
                for a in addresses.get(name, [])
                if a.family in (socket.AF_INET, socket.AF_INET6)
            ]
            rows.append(
                dict(
                    name=name,
                    up=bool(name in stats and stats[name].isup),
                    addresses=ips,
                    rx=io.bytes_recv,
                    tx=io.bytes_sent,
                    download=delta(
                        io.bytes_recv, old.bytes_recv if old else None, seconds
                    ),
                    upload=delta(
                        io.bytes_sent, old.bytes_sent if old else None, seconds
                    ),
                )
            )
        self.network = counters
        return sorted(rows, key=lambda r: (r["up"], r["rx"] + r["tx"]), reverse=True)

    def sample(self, cfg):
        now = time.monotonic()
        seconds = now - self.last if self.last is not None else 0
        self.last = now
        cpu = psutil.cpu_percent()
        cores = psutil.cpu_percent(percpu=True)
        try:
            freq = psutil.cpu_freq()
        except (OSError, NotImplementedError):
            freq = None
        vm, swap = psutil.virtual_memory(), psutil.swap_memory()
        disk = psutil.disk_usage(cfg["mount"])
        enabled = cfg["modules"]
        interfaces = self.interfaces(seconds) if enabled["network"] else []
        if not enabled["network"]:
            self.network = {}
        voltage, throttle, limit = (
            firmware() if self.has_firmware and enabled["firmware"] else (None,) * 3
        )
        tasks = self.tasks.sample(
            cfg["top"] if enabled["processes"] else 0, enabled["threads"]
        )
        data = dict(
            **self.info,
            **tasks,
            time=int(time.time()),
            uptime=int(time.time() - psutil.boot_time()),
            cpu=cpu if seconds else None,
            cores=cores if seconds else [None] * len(cores),
            mhz=round(freq.current) if freq and freq.current else None,
            load=os.getloadavg(),
            temperature=temperature(),
            voltage=voltage,
            throttle=throttle,
            limit=limit,
            ram=vm.percent,
            memory=dict(
                total=vm.total,
                used=vm.total - vm.available,
                available=vm.available,
                cache=getattr(vm, "cached", None),
            ),
            swap=swap.percent,
            swap_used=swap.used,
            swap_total=swap.total,
            disk=disk.percent,
            storage=dict(
                total=disk.total, free=disk.free, used=disk.used, mount=cfg["mount"]
            ),
            network=interfaces,
            services=service_states(cfg["services"] if enabled["services"] else []),
        )
        for field in ("download", "upload"):
            rates = [i[field] for i in interfaces if i[field] is not None]
            data[field] = sum(rates) if rates else None
        return data

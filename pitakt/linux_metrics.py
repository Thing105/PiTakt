"""Read Linux CPU, memory, process and interface counters directly."""

import os
import socket
from pathlib import Path
from struct import Struct

PROC = Path("/proc")
SYS = Path("/sys")
CLOCK_TICKS = os.sysconf("SC_CLK_TCK")
PAGE_SIZE = os.sysconf("SC_PAGE_SIZE")
NL_HEADER = Struct("=IHHII")
ADDR_HEADER = Struct("=BBBBI")
ATTR_HEADER = Struct("=HH")


def read(path):
    try:
        return path.read_text(errors="replace").strip("\x00\n ")
    except OSError:
        return ""


def cpu_times(text):
    counters = {}
    for line in text.splitlines():
        name, _, fields = line.partition(" ")
        if name != "cpu" and not (name.startswith("cpu") and name[3:].isdigit()):
            break
        values = tuple(map(int, fields.split()[:8]))
        if len(values) >= 5:
            counters[name] = values
    return counters


def cpu_percent(current, previous):
    if previous is None:
        return None
    changes = [max(value - old, 0) for value, old in zip(current, previous)]
    total = sum(changes)
    return round(100 * (total - changes[3] - changes[4]) / total, 1) if total else 0.0


def memory_values(text):
    memory = {}
    for line in text.splitlines():
        name, _, fields = line.partition(":")
        if name in {
            "MemTotal",
            "MemAvailable",
            "MemFree",
            "Cached",
            "SReclaimable",
            "Buffers",
            "SwapTotal",
            "SwapFree",
        }:
            memory[name] = int(fields.split()[0]) * 1024
    total = memory["MemTotal"]
    cache = memory["Cached"] + memory.get("SReclaimable", 0)
    available = min(
        total, memory.get("MemAvailable", memory["MemFree"] + memory["Buffers"] + cache)
    )
    return (
        dict(total=total, used=total - available, available=available, cache=cache),
        memory["SwapTotal"],
        memory["SwapTotal"] - memory["SwapFree"],
    )


def parse_task_stat(text):
    # The comm field can contain both spaces and parentheses.
    left, separator, raw = text.rpartition(")")
    if not separator:
        return None
    fields = raw.split()
    try:
        return (
            left.split("(", 1)[1][:64],
            int(fields[11]) + int(fields[12]),
            int(fields[17]),
            int(fields[19]),
            max(0, int(fields[21]) * PAGE_SIZE),
        )
    except (IndexError, ValueError):
        return None


def disk_values(mount):
    fs = os.statvfs(mount)
    size = fs.f_frsize
    used = (fs.f_blocks - fs.f_bfree) * size
    free = fs.f_bavail * size
    percent = round(100 * used / (used + free), 1) if used + free else 0.0
    return dict(total=fs.f_blocks * size, used=used, free=free, mount=mount), percent


def network_counters(text):
    counters = {}
    for line in text.splitlines()[2:]:
        name, _, fields = line.rpartition(":")
        values = fields.split()
        if len(values) >= 9 and name.strip() != "lo":
            counters[name.strip()] = int(values[0]), int(values[8])
    return counters


def interface_address(message, by_index):
    family, _, _, scope, index = ADDR_HEADER.unpack_from(message)
    name = by_index.get(index)
    size = {socket.AF_INET: 4, socket.AF_INET6: 16}.get(family)
    if name is None or size is None:
        return None
    local = address = None
    offset = ADDR_HEADER.size
    while offset + ATTR_HEADER.size <= len(message):
        length, kind = ATTR_HEADER.unpack_from(message, offset)
        if length < ATTR_HEADER.size or offset + length > len(message):
            break
        value = message[offset + ATTR_HEADER.size : offset + length]
        if len(value) == size:
            if kind == 2:  # IFA_LOCAL
                local = value
            elif kind == 1:  # IFA_ADDRESS, possibly a point-to-point peer
                address = value
        offset += (length + 3) & ~3
    target = local or address
    if target is None:
        return None
    ip = socket.inet_ntop(family, target)
    if family == socket.AF_INET6 and scope == 253:
        ip += "%" + name
    return name, ip


def interface_addresses():
    """Fetch IPv4 and IPv6 addresses with one read-only route-netlink dump."""
    addresses = {}
    try:
        by_index = dict(socket.if_nameindex())
        with socket.socket(
            socket.AF_NETLINK, socket.SOCK_RAW, socket.NETLINK_ROUTE
        ) as sock:
            sock.settimeout(0.25)
            sock.bind((0, 0))
            payload = ADDR_HEADER.pack(socket.AF_UNSPEC, 0, 0, 0, 0)
            # RTM_GETADDR with NLM_F_REQUEST | NLM_F_DUMP.
            sock.sendto(
                NL_HEADER.pack(NL_HEADER.size + len(payload), 22, 0x301, 1, 0)
                + payload,
                (0, 0),
            )
            for _ in range(32):
                data, _, flags, sender = sock.recvmsg(32768)
                if flags & socket.MSG_TRUNC:
                    break
                if sender[0] != 0:
                    continue
                offset = 0
                while offset + NL_HEADER.size <= len(data):
                    length, kind, _, sequence, _ = NL_HEADER.unpack_from(data, offset)
                    if length < NL_HEADER.size or offset + length > len(data):
                        return addresses
                    if sequence == 1:
                        if kind in (2, 3):  # NLMSG_ERROR or NLMSG_DONE
                            return addresses
                        if kind == 20 and length >= NL_HEADER.size + ADDR_HEADER.size:
                            item = interface_address(
                                data[offset + NL_HEADER.size : offset + length],
                                by_index,
                            )
                            if item is not None:
                                name, ip = item
                                addresses.setdefault(name, []).append(ip)
                    offset += (length + 3) & ~3
    except OSError:
        pass
    return addresses


def frequency_mhz():
    values = []
    for path in (SYS / "devices/system/cpu").glob("cpu[0-9]*/cpufreq/scaling_cur_freq"):
        raw = read(path)
        if raw.isdigit():
            values.append(int(raw) / 1000)
    if not values:
        for line in read(PROC / "cpuinfo").splitlines():
            field, _, raw = line.partition(":")
            if field.strip() == "cpu MHz":
                try:
                    values.append(float(raw))
                except ValueError:
                    pass
    return round(sum(values) / len(values)) if values else None


def temperature():
    values = []
    for zone in (SYS / "class/thermal").glob("thermal_zone*"):
        if read(zone / "type").lower() in {
            "cpu-thermal",
            "cpu_thermal",
            "x86_pkg_temp",
            "soc_thermal",
        }:
            raw = read(zone / "temp")
            if raw.lstrip("-").isdigit():
                values.append(int(raw) / 1000)
    if not values:
        for chip in (SYS / "class/hwmon").glob("hwmon*"):
            if read(chip / "name") in {
                "cpu_thermal",
                "coretemp",
                "k10temp",
                "zenpower",
                "soc_thermal",
            }:
                for path in chip.glob("temp*_input"):
                    raw = read(path)
                    if raw.lstrip("-").isdigit():
                        values.append(int(raw) / 1000)
    valid = [value for value in values if -50 < value < 180]
    return round(max(valid), 1) if valid else None

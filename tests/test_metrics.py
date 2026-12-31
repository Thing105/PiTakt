from socket import AF_INET

from pitakt import linux_metrics as linux
from pitakt import metrics


def test_delta():
    assert metrics.delta(100, 40, 3) == 20
    assert metrics.delta(2, 4, 1) is None
    assert metrics.delta(3, None, 2) is None
    assert metrics.delta(1, 0, 0) is None


def task_stat(pid, *, total_ticks, start):
    fields = ["0"] * 22
    fields[0] = "S"
    fields[11] = str(total_ticks)
    fields[17] = "1"
    fields[19] = str(start)
    fields[21] = "32"
    return f"{pid} (worker ) with spaces) " + " ".join(fields)


def test_tasks(monkeypatch, tmp_path):
    process = tmp_path / "42"
    thread = process / "task" / "43"
    thread.mkdir(parents=True)
    (process / "stat").write_text(task_stat(42, total_ticks=300, start=10))
    (thread / "stat").write_text(task_stat(43, total_ticks=300, start=11))
    now = 1
    monkeypatch.setattr(linux, "PROC", tmp_path)
    monkeypatch.setattr(linux, "CLOCK_TICKS", 100)
    monkeypatch.setattr(metrics.time, "monotonic", lambda: now)
    tasks = metrics.Tasks()
    initial = tasks.sample(5, True, 4)
    assert initial["top"]["cpu"][0]["cpu"] is None
    assert initial["top"]["cpu"][0]["name"] == "worker ) with spaces"
    assert initial["threads"] == initial["processes"] == 1
    now += 4
    (process / "stat").write_text(task_stat(42, total_ticks=400, start=10))
    (thread / "stat").write_text(task_stat(43, total_ticks=400, start=11))
    top = tasks.sample(5, True, 4)["top"]
    assert top["cpu"][0]["cpu"] == top["threads"][0]["cpu"] == 6.2
    assert top["threads"][0]["tid"] == 43
    assert top["ram"][0]["rss"] == 32 * linux.PAGE_SIZE
    (process / "stat").write_text(task_stat(42, total_ticks=500, start=12))
    now += 1
    assert tasks.sample(5, False, 4)["top"]["cpu"][0]["cpu"] is None


def test_cpu_excludes_idle_iowait_and_guest_double_count():
    previous = linux.cpu_times("cpu  10 0 2 80 6 0 0 0 3 0\nintr 888")["cpu"]
    after = linux.cpu_times("cpu  20 0 4 100 8 0 0 0 8 0\nintr 888")["cpu"]
    assert linux.cpu_percent(after, previous) == 35.3


def test_memory_and_swap_uses_available_pages():
    info = """MemTotal: 1024 kB
MemFree: 300 kB
MemAvailable: 600 kB
Buffers: 12 kB
Cached: 300 kB
SReclaimable: 20 kB
SwapTotal: 256 kB
SwapFree: 220 kB
"""
    memory, swap, used_swap = linux.memory_values(info)
    assert memory == dict(
        total=1024**2, available=600 * 1024, used=424 * 1024, cache=320 * 1024
    )
    assert swap == 256 * 1024
    assert used_swap == 36 * 1024


def test_netlink_prefers_local_address_over_peer():
    payload = (
        linux.ADDR_HEADER.pack(AF_INET, 24, 0, 0, 2)
        + linux.ATTR_HEADER.pack(8, 1)
        + bytes([10, 0, 0, 2])
        + linux.ATTR_HEADER.pack(8, 2)
        + bytes([10, 0, 0, 1])
    )
    assert linux.interface_address(payload, {2: "eth0"}) == ("eth0", "10.0.0.1")


def test_firmware(monkeypatch):
    monkeypatch.setattr(
        metrics.subprocess, "check_output", lambda *a, **k: "throttled=0x50008"
    )
    assert metrics.firmware() == (False, False, True)


def test_real_tasks_and_netlink():
    assert metrics.Tasks().sample(5, True, 4)["top"]["threads"]
    assert "127.0.0.1" in linux.interface_addresses()["lo"]

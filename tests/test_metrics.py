from types import SimpleNamespace
from unittest.mock import MagicMock

from pitakt import metrics


def test_delta():
    assert metrics.delta(100, 40, 3) == 20
    assert metrics.delta(2, 4, 1) is None
    assert metrics.delta(3, None, 2) is None
    assert metrics.delta(1, 0, 0) is None


def test_tasks(monkeypatch):
    process = MagicMock(pid=42)
    process.create_time.return_value = 10
    process.name.return_value = "worker"
    process.num_threads.return_value = 1
    process.memory_info.return_value.rss = 456
    monkeypatch.setattr(metrics.psutil, "process_iter", lambda: [process])
    now = 1
    monkeypatch.setattr(metrics.time, "monotonic", lambda: now)
    counter = SimpleNamespace(user=1, system=2, id=43)
    process.cpu_times.return_value = counter
    thread = SimpleNamespace(user_time=1, system_time=2, id=43)
    process.threads.return_value = [thread]
    tasks = metrics.Tasks()
    assert tasks.sample(5, True)["top"]["cpu"][0]["cpu"] is None
    now += 4
    counter.user += 1
    thread.system_time += 1
    top = tasks.sample(5, True)["top"]
    assert top["cpu"][0]["cpu"] == top["threads"][0]["cpu"] == 25
    assert top["threads"][0]["tid"] == 43
    process.create_time.return_value = 12
    now += 1
    assert tasks.sample(5, False)["top"]["cpu"][0]["cpu"] is None


def test_firmware(monkeypatch):
    monkeypatch.setattr(
        metrics.subprocess, "check_output", lambda *a, **k: "throttled=0x50008"
    )
    assert metrics.firmware() == (False, False, True)


def test_real_tasks():
    assert metrics.Tasks().sample(5, True)["top"]["threads"]

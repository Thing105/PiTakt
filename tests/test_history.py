from contextlib import closing
from types import SimpleNamespace
from unittest.mock import patch

from webtest import TestApp as Client

from pitakt.config import DEFAULTS, FIELDS, Config
from pitakt.history import History
from pitakt.web import create_app

NOW = 1_800_000_000


def settings(**overrides):
    return dict(DEFAULTS["history"], enabled=True, **overrides)


def observation(timestamp, cpu=25):
    return dict.fromkeys(FIELDS, 42) | {"time": timestamp, "cpu": cpu}


def rows(recorder, window, now=NOW):
    with patch("pitakt.history.time", SimpleNamespace(time=lambda: now)):
        return recorder.query(window)["rows"]


def test_sampling_batches_and_metric_selection(tmp_path):
    recorder = History(tmp_path, settings(fields=["cpu", "ram"]))
    assert rows(recorder, "1h") == []
    assert not recorder.path.exists()

    recorder.sample(observation(NOW - 300), 0)
    recorder.sample(observation(NOW - 299), 1)
    assert rows(recorder, "1h") == [(NOW - 300, 25, 42)]
    for elapsed in range(60, 300, 60):
        recorder.sample(observation(NOW - 300 + elapsed), elapsed)
    assert len(rows(recorder, "1h")) == 1

    recorder.sample(observation(NOW, cpu=None), 300)
    recorded = rows(recorder, "1h")
    assert len(recorded) == 6 and recorded[-1] == (NOW, None, 42)
    with recorder.connection(readonly=True) as db:
        assert db.execute(
            "SELECT max(temperature), max(swap) FROM samples"
        ).fetchone() == (None, None)


def test_retention_and_bucket_limit(tmp_path):
    recorder = History(tmp_path, settings(days=1, fields=["cpu"]))
    with patch("pitakt.history.PRUNE_BATCH", 2):
        recorder.sample(observation(NOW - 2 * 86400), 0)
        recorder.sample(observation(NOW), 60)
        assert recorder.flush(NOW)

    with recorder.connection() as db:
        assert db.execute("SELECT ts FROM samples").fetchall() == [(NOW,)]
        db.executemany(
            "INSERT INTO samples (ts, cpu) VALUES (?, ?)",
            [(NOW - offset, 1) for offset in range(1, 3599)],
        )

    assert len(rows(recorder, "1h")) <= 360


def test_database_failure_keeps_buffer_bounded(tmp_path):
    recorder = History(tmp_path / "missing", settings(fields=["cpu"]))
    for index in range(50):
        recorder.sample(observation(NOW + 60 * index), 60 * index)
    assert len(recorder.pending) == 32
    assert recorder.pending[-1][0] == NOW + 60 * 49


def test_query_averages_each_bucket_and_ignores_null_values(tmp_path):
    recorder = History(tmp_path, settings(fields=["cpu"]))
    recorder.sample(observation(NOW - 6, cpu=25), 0)
    recorder.sample(observation(NOW - 4, cpu=75), 60)
    recorder.sample(observation(NOW, cpu=None), 120)
    recorder.sample(observation(NOW + 1, cpu=100), 180)
    assert recorder.flush(NOW)
    assert rows(recorder, "1h") == [(NOW, 50)]


def test_storage_pressure_evicts_oldest_rows(tmp_path, monkeypatch):
    monkeypatch.setattr("pitakt.history.MAX_PAGES", 32)
    monkeypatch.setattr("pitakt.history.PRUNE_BATCH", 1000)
    recorder = History(tmp_path, settings(fields=list(FIELDS)))
    recorder.sample(observation(NOW - 1500), 0)
    with closing(recorder.connection()) as db, db:
        db.executemany(
            "INSERT INTO samples VALUES(?,?,?,?,?,?,?,?)",
            (
                (NOW - offset, *(offset / 7 for _ in FIELDS))
                for offset in range(1499, 0, -1)
            ),
        )
        assert 16 <= db.execute("PRAGMA page_count").fetchone()[0] <= 32

    recorder.sample(observation(NOW), 60)
    assert recorder.flush(NOW)
    with closing(recorder.connection(readonly=True)) as db:
        first, last = db.execute("SELECT min(ts), max(ts) FROM samples").fetchone()
        assert first > NOW - 1500
        assert last == NOW
    assert recorder.path.stat().st_size <= 32 * 4096


def test_api_is_private_and_disabled_by_default(tmp_path):
    cfg = Config.create(tmp_path, "operator", "example-test-password")
    client = Client(create_app(cfg, lambda: {"cpu": 22.5}))
    assert cfg.data["history"]["enabled"] is False
    client.get("/api/history", status=401)
    client.post_json(
        "/api/login",
        {"username": "operator", "password": "example-test-password"},
        headers={"X-PiTakt": "1"},
    )
    assert client.get("/api/history").json == {
        "enabled": False,
        "fields": [],
        "rows": [],
    }
    client.get("/api/history?range=2h", status=400)
    assert client.get("/api/live").json["data"]["cpu"] == 22.5
    assert not (tmp_path / "history.sqlite").exists()


def test_api_reads_recorded_data(tmp_path):
    cfg = Config.create(tmp_path, "operator", "example-test-password")
    recorder = History(tmp_path, settings(fields=["ram"]))
    recorder.sample(observation(NOW), 0)
    client = Client(create_app(cfg, lambda: None, recorder))
    client.post_json(
        "/api/login",
        {"username": "operator", "password": "example-test-password"},
        headers={"X-PiTakt": "1"},
    )
    with patch("pitakt.history.time", SimpleNamespace(time=lambda: NOW)):
        result = client.get("/api/history?range=30d").json
    assert result == {
        "enabled": True,
        "fields": ["ram"],
        "rows": [[NOW, 42]],
        "start": NOW - 86400 * 7 + 1,
        "end": NOW,
        "bucket_seconds": 1680,
    }

    recorder.path.write_bytes(b"not a database")
    client.get("/api/history", status=503)

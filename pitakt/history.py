"""One writer with small batches and bounded, read-only range queries."""

import sqlite3
import time
from collections import deque
from contextlib import closing
from threading import RLock

from .config import FIELDS


class History:
    def __init__(self, path):
        self.path = path / "history.sqlite"
        self.lock = RLock()
        self.pending = deque(maxlen=32)
        self.due = self.last_flush = 0
        self.policy = None

    def sample(self, data, cfg, now):
        with self.lock:
            if cfg != self.policy:
                if self.pending:
                    self.flush(data["time"], cfg["days"])
                self.due = 0
                self.policy = cfg
            if not cfg["enabled"] or now < self.due:
                return
            self.due = now + cfg["interval"] - 0.05
            self.pending.append(
                (
                    data["time"],
                    *(data[k] if k in cfg["fields"] else None for k in FIELDS),
                )
            )
            if len(self.pending) >= 5 or now - self.last_flush >= 300:
                self.flush(data["time"], cfg["days"])
                self.last_flush = now

    def flush(self, timestamp, days):
        with self.lock:
            if not self.pending:
                return
            with closing(sqlite3.connect(self.path, timeout=1)) as db, db:
                db.execute("PRAGMA max_page_count=32768")
                db.execute(
                    "CREATE TABLE IF NOT EXISTS samples (ts INTEGER PRIMARY KEY,"
                    + ",".join(k + " REAL" for k in FIELDS)
                    + ")"
                )
                db.execute(
                    "DELETE FROM samples WHERE ts < ?", (timestamp - days * 86400,)
                )
                db.executemany(
                    "INSERT OR REPLACE INTO samples VALUES(?,?,?,?,?,?,?,?)",
                    self.pending,
                )
                # Cap long, high-frequency configurations at about one million rows.
                if db.execute("PRAGMA page_count").fetchone()[0] > 12000:
                    db.execute(
                        "DELETE FROM samples WHERE ts < (SELECT ts FROM samples ORDER BY ts DESC LIMIT 1 OFFSET 999999)"
                    )
            self.pending.clear()

    def query(self, hours, days):
        if hours not in (1, 24, 168, 720):
            raise ValueError
        start = int(time.time()) - min(hours * 3600, days * 86400)
        width = max(1, hours * 3600 // 360)
        with self.lock:
            tail = list(self.pending)
        rows = []
        if self.path.exists():
            with closing(
                sqlite3.connect(self.path.as_uri() + "?mode=ro", uri=True, timeout=1)
            ) as db:
                columns = ",".join("avg(" + k + ")" for k in FIELDS)
                rows = db.execute(
                    "SELECT max(ts),"
                    + columns
                    + " FROM samples WHERE ts>=? GROUP BY ts/? ORDER BY 1",
                    (start, width),
                ).fetchall()
        last = rows[-1][0] if rows else start - 1
        rows.extend(r for r in tail if r[0] > last)
        return {"fields": FIELDS, "rows": rows}

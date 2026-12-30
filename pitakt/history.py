"""Record and aggregate local metrics with bounded SQLite memory and storage."""

import logging
import sqlite3
import time
from collections import deque
from contextlib import closing

from .config import FIELDS

MAX_PAGES = 2048
PRUNE_BATCH = 4096
MAX_POINTS = 360
WINDOWS = {"1h": 3600, "24h": 86400, "7d": 604800, "30d": 2592000}
LOGGER = logging.getLogger(__name__)


class History:
    def __init__(self, path, config):
        self.path = (path / "history.sqlite").resolve()
        self.interval = config["interval"]
        self.days = config["days"]
        self.fields = tuple(field for field in FIELDS if field in config["fields"])
        self.pending = deque(maxlen=32)
        self.due = None
        self.last_flush = None
        self.retry_after = 0

    def connection(self, readonly=False):
        if readonly:
            destination = self.path.as_uri() + "?mode=ro"
        else:
            destination = str(self.path)
        db = sqlite3.connect(destination, timeout=0.15, uri=readonly)
        try:
            db.execute("PRAGMA cache_size=-128")
            db.execute("PRAGMA mmap_size=0")
            db.execute("PRAGMA temp_store=FILE")
        except sqlite3.Error:
            db.close()
            raise
        return db

    def sample(self, data, now):
        if self.due is None or now + 0.05 >= self.due:
            if self.due is None:
                self.due = now + self.interval
            else:
                periods = 1 + max(0, int((now - self.due) // self.interval))
                self.due += self.interval * periods
            self.pending.append(
                (data["time"], *(data[k] if k in self.fields else None for k in FIELDS))
            )

        if (
            self.pending
            and now >= self.retry_after
            and (
                self.last_flush is None
                or len(self.pending) >= 5
                or now - self.last_flush >= 300
            )
        ):
            if self.flush(data["time"]):
                self.last_flush = now
            else:
                self.retry_after = now + 60

    def flush(self, timestamp):
        if not self.pending:
            return True
        try:
            with closing(self.connection()) as db, db:
                db.execute("PRAGMA page_size=4096")
                db.execute(f"PRAGMA max_page_count={MAX_PAGES}")
                db.execute(
                    "CREATE TABLE IF NOT EXISTS samples (ts INTEGER PRIMARY KEY,"
                    + ",".join(k + " REAL" for k in FIELDS)
                    + ")"
                )
                db.execute(
                    "DELETE FROM samples WHERE ts IN ("
                    "SELECT ts FROM samples WHERE ts < ? ORDER BY ts LIMIT ?)",
                    (timestamp - self.days * 86400, PRUNE_BATCH),
                )
                pages = db.execute("PRAGMA page_count").fetchone()[0]
                free = db.execute("PRAGMA freelist_count").fetchone()[0]
                if pages - free >= MAX_PAGES - 16:
                    db.execute(
                        "DELETE FROM samples WHERE ts IN (SELECT ts FROM samples ORDER BY ts LIMIT ?)",
                        (PRUNE_BATCH,),
                    )
                db.executemany(
                    "INSERT OR REPLACE INTO samples VALUES(?,?,?,?,?,?,?,?)",
                    self.pending,
                )
        except (sqlite3.Error, OSError):
            LOGGER.warning("Could not save PiTakt history. Live monitoring continues.")
            return False
        self.pending.clear()
        return True

    def query(self, duration):
        now = int(time.time())
        span = min(WINDOWS[duration], self.days * 86400)
        start = now - span + 1
        width = (span + MAX_POINTS - 1) // MAX_POINTS
        rows = []
        if self.path.is_file():
            with closing(self.connection(readonly=True)) as db:
                # Read every bucket from the same snapshot during retention pruning.
                db.execute("BEGIN")
                columns = ",".join("avg(" + key + ")" for key in self.fields)
                sql = (
                    "SELECT max(ts),"
                    + columns
                    + " FROM samples WHERE ts BETWEEN ? AND ?"
                )
                # Each bucket uses the timestamp index and needs no temporary sort.
                for first in range(start, now + 1, width):
                    bucket = db.execute(
                        sql, (first, min(first + width - 1, now))
                    ).fetchone()
                    if bucket[0] is not None:
                        rows.append(bucket)
        return {
            "enabled": True,
            "fields": self.fields,
            "rows": rows,
            "start": start,
            "end": now,
            "bucket_seconds": width,
        }

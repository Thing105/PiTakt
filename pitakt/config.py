"""Configuration, validation and private local files."""

import hashlib
import hmac
import ipaddress
import os
import re
import secrets
import tempfile
import threading
import tomllib
from copy import deepcopy
from pathlib import Path
from urllib.parse import urlsplit

import tomli_w

FIELDS = ("cpu", "temperature", "ram", "swap", "disk", "download", "upload")
THRESHOLDS = dict(
    temperature=70,
    critical=80,
    cpu=90,
    ram=90,
    swap=75,
    disk=90,
    voltage=1,
    throttle=1,
    service=1,
)
DEFAULTS = {
    "host": "127.0.0.1",
    "port": 8765,
    "secure_cookie": False,
    "mount": "/",
    "interval": 5,
    "session_minutes": 60,
    "top": 5,
    "services": [],
    "modules": dict(
        processes=True, threads=False, services=True, network=True, firmware=True
    ),
    "history": dict(enabled=False, interval=60, days=7, fields=list(FIELDS[:5])),
    "ntfy": dict(
        enabled=False,
        automatic=False,
        server="https://ntfy.sh",
        topic="",
        priority=3,
        recovery=True,
        snapshot="off",
        retries=2,
    ),
    "rules": {
        key: dict(
            enabled=True,
            threshold=value,
            duration=60 if key == "cpu" else 0,
            hysteresis=0 if value == 1 else 3,
            cooldown=900,
        )
        for key, value in THRESHOLDS.items()
    },
}
EDITABLE = (
    "interval",
    "session_minutes",
    "top",
    "services",
    "modules",
    "history",
    "rules",
)
PUSH_EDITABLE = ("enabled", "automatic", "priority", "recovery", "snapshot", "retries")


def check(ok):
    if not ok:
        raise ValueError("Invalid configuration")


def valid_token(token):
    return isinstance(token, str) and re.fullmatch(r"[A-Za-z0-9._~-]{0,256}", token)


def merge(base, patch):
    check(type(patch) is dict)
    for k, v in patch.items():
        check(k in base and type(v) is type(base[k]))
        if isinstance(v, dict):
            merge(base[k], v)
        else:
            base[k] = v
    return base


def validate(c):
    ipaddress.ip_address(c["host"])
    check(
        1 <= c["port"] <= 65535
        and Path(c["mount"]).is_absolute()
        and Path(c["mount"]).is_dir()
    )
    check(
        1 <= c["interval"] <= 300
        and 1 <= c["top"] <= 50
        and 1 <= c["session_minutes"] <= 1440
    )
    check(
        len(c["services"]) <= 32
        and all(
            isinstance(s, str)
            and re.fullmatch(r"[a-zA-Z0-9_][a-zA-Z0-9_@.:-]{0,180}\.service", s)
            for s in c["services"]
        )
    )
    h = c["history"]
    check(10 <= h["interval"] <= 86400 and 1 <= h["days"] <= 365)
    check(not h["enabled"] or (h["interval"] >= c["interval"] and h["fields"]))
    check(len(h["fields"]) <= len(FIELDS) and all(f in FIELDS for f in h["fields"]))
    n = c["ntfy"]
    server = urlsplit(n["server"])
    check(
        server.hostname
        and (
            server.scheme == "https"
            or (server.scheme == "http" and server.hostname in ("127.0.0.1", "::1"))
        )
        and server.username is None
        and server.password is None
        and not (server.query or server.fragment)
        and re.fullmatch(r"(?:/[A-Za-z0-9._~%-]+)*/?", server.path)
        and all(32 < ord(char) < 127 for char in n["server"])
    )
    check(server.port is None or server.port > 0)
    check(
        re.fullmatch(r"[a-zA-Z0-9_-]{0,64}", n["topic"])
        and (n["topic"] or not n["enabled"])
    )
    check(
        1 <= n["priority"] <= 5
        and 0 <= n["retries"] <= 3
        and n["snapshot"] in ("off", "cpu", "ram", "threads")
    )
    for name, rule in c["rules"].items():
        check(0 <= rule["duration"] <= 86400 and 0 <= rule["cooldown"] <= 604800)
        check(
            1
            <= rule["threshold"]
            <= (150 if name in ("temperature", "critical") else 100)
        )
        check(0 <= rule["hysteresis"] < rule["threshold"])
        if THRESHOLDS[name] == 1:
            check(rule["threshold"] == 1)
    check(c["rules"]["temperature"]["threshold"] < c["rules"]["critical"]["threshold"])
    return c


def save(path, data):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        try:
            tomli_w.dump(data, f)
            f.flush()
            os.fsync(f.fileno())
            os.replace(f.name, path)
        finally:
            Path(f.name).unlink(missing_ok=True)


def hashed(password, salt=None):
    check(isinstance(password, str) and 12 <= len(password) <= 256)
    salt = salt or secrets.token_hex(16)
    digest = hashlib.pbkdf2_hmac(
        "sha256", password.encode(), bytes.fromhex(salt), 600_000
    )
    return salt + "$" + digest.hex()


class Config:
    def __init__(self, path):
        self.path = path
        self.lock = threading.RLock()
        self.file = path / "config.toml"
        self.secret = path / "credentials.toml"
        self.data = validate(
            merge(deepcopy(DEFAULTS), tomllib.loads(self.file.read_text()))
        )
        self.auth = tomllib.loads(self.secret.read_text())
        check(
            isinstance(self.auth.get("username"), str) and self.auth["username"].strip()
        )
        check(re.fullmatch(r"[0-9a-f]{32}\$[0-9a-f]{64}", self.auth.get("hash", "")))
        token = self.auth.get("token", "")
        check(valid_token(token))
        check(
            not (token and self.data["ntfy"]["enabled"])
            or urlsplit(self.data["ntfy"]["server"]).scheme == "https"
        )

    @classmethod
    def create(cls, path, username, password):
        check(username.strip() and len(username) <= 64)
        digest = hashed(password)
        path.mkdir(mode=0o700, parents=True, exist_ok=True)
        if (path / "credentials.toml").exists():
            raise FileExistsError
        config_file = path / "config.toml"
        if config_file.exists():
            validate(merge(deepcopy(DEFAULTS), tomllib.loads(config_file.read_text())))
        else:
            save(
                config_file,
                {k: v for k, v in DEFAULTS.items() if k != "services"},
            )
        save(path / "credentials.toml", dict(username=username, hash=digest, token=""))
        return cls(path)

    def verify(self, name, password):
        if not isinstance(password, str) or not 12 <= len(password) <= 256:
            return False
        stored = self.auth["hash"]
        return (
            hmac.compare_digest(stored, hashed(password, stored.split("$")[0]))
            and name == self.auth["username"]
        )

    def credentials(self, **items):
        with self.lock:
            auth = dict(self.auth, **items)
            save(self.secret, auth)
            self.auth = auth

    def public(self):
        c = self.data
        return {
            **{k: c[k] for k in EDITABLE},
            "ntfy": {k: c["ntfy"][k] for k in PUSH_EDITABLE},
        }

    def update(self, patch):
        with self.lock:
            public = merge(deepcopy(self.public()), patch)
            updated = validate(merge(deepcopy(self.data), public))
            save(self.file, updated)
            self.data = updated

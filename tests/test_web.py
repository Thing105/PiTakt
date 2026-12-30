from copy import deepcopy
from types import SimpleNamespace

import pytest
from webtest import TestApp as Client

from pitakt import web
from pitakt.config import DEFAULTS, Config, save
from pitakt.web import create_app

PASSWORD = "example-test-password"
HEADERS = {"X-PiTakt": "1"}


def test_session_and_csrf(tmp_path):
    cfg = Config.create(tmp_path, "operator", PASSWORD)
    client = Client(create_app(cfg, lambda: {"cpu": 22.5}))
    assert client.get("/").headers["Content-Security-Policy"]
    client.get("/api/live", status=401)
    creds = {"username": "operator", "password": PASSWORD}
    client.post_json("/api/login", creds, status=403)
    cookie = client.post_json("/api/login", creds, headers=HEADERS).headers[
        "Set-Cookie"
    ]
    assert "httponly" in cookie.lower() and "samesite=strict" in cookie.lower()
    assert client.get("/api/live").json["data"]["cpu"] == 22.5
    client.post_json("/api/login", creds, headers=HEADERS, status=429)
    client.post_json("/api/logout", {}, status=403)
    client.post_json("/api/logout", {}, headers=HEADERS)
    client.get("/api/live", status=401)


def test_fixed_routes_and_body_limits(tmp_path):
    cfg = Config.create(tmp_path, "operator", PASSWORD)
    client = Client(create_app(cfg, lambda: {"cpu": 22.5}))
    head = client.head("/assets/app.css")
    assert not head.body
    assert int(head.headers["Content-Length"]) > 0
    assert client.get("/assets/app.css").content_type == "text/css"
    client.get("/assets/config.toml", status=404)
    assert client.get("/api/login", status=405).headers["Allow"] == "POST"
    client.post(
        "/api/login",
        b"{bad",
        content_type="application/json",
        headers=HEADERS,
        status=400,
    )
    client.post(
        "/api/login",
        b"x" * 4097,
        content_type="application/json",
        headers=HEADERS,
        status=400,
    )


def test_password_change_invalidates_session(tmp_path):
    cfg = Config.create(tmp_path, "operator", PASSWORD)
    client = Client(create_app(cfg, lambda: None))
    client.post_json(
        "/api/login", {"username": "operator", "password": PASSWORD}, headers=HEADERS
    )
    client.get("/api/live", status=503)
    new = "example-test-password-new"
    client.post_json(
        "/api/password", {"current": PASSWORD, "password": new}, headers=HEADERS
    )
    client.get("/api/live", status=401)
    assert Config(tmp_path).verify("operator", new)
    assert not Config(tmp_path).verify("operator", PASSWORD)
    assert (tmp_path / "credentials.toml").stat().st_mode & 0o077 == 0


def test_configuration_rejects_bad_interval(tmp_path):
    settings = deepcopy(DEFAULTS)
    settings["interval"] = 0
    save(tmp_path / "config.toml", settings)
    with pytest.raises(ValueError):
        Config.create(tmp_path, "operator", PASSWORD)
    assert not (tmp_path / "credentials.toml").exists()


def test_session_expiry_and_secure_cookie(tmp_path, monkeypatch):
    now = 100
    monkeypatch.setattr(web, "time", SimpleNamespace(monotonic=lambda: now))
    cfg = Config.create(tmp_path, "operator", PASSWORD)
    cfg.data.update(secure_cookie=True, session_minutes=1)
    client = Client(create_app(cfg, lambda: {"cpu": 10}))
    cookie = client.post_json(
        "https://localhost/api/login",
        {"username": "operator", "password": PASSWORD},
        headers=HEADERS,
    ).headers["Set-Cookie"]
    assert "; Secure" in cookie
    client.get("https://localhost/api/live", status=200)
    now += 60
    client.get("https://localhost/api/live", status=401)

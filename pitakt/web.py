"""Small WSGI application for the dashboard's fixed set of routes."""

import json
import secrets
import threading
import time
from http import HTTPStatus
from http.cookies import CookieError, SimpleCookie
from pathlib import Path
from urllib.parse import parse_qs

from .config import hashed

STATIC = Path(__file__).with_name("static")
COOKIE = "pitakt_session"
ASSETS = {
    "/": ("index.html", "text/html; charset=utf-8"),
    "/monitor": ("index.html", "text/html; charset=utf-8"),
    "/history": ("index.html", "text/html; charset=utf-8"),
    "/processes": ("index.html", "text/html; charset=utf-8"),
    "/settings": ("index.html", "text/html; charset=utf-8"),
    "/alerts": ("index.html", "text/html; charset=utf-8"),
    "/assets/app.js": ("app.js", "text/javascript; charset=utf-8"),
    "/assets/app.css": ("app.css", "text/css; charset=utf-8"),
    "/assets/pitakt-icon.png": ("pitakt-icon.png", "image/png"),
    "/assets/ntfy-google-play.png": ("ntfy-google-play.png", "image/png"),
    "/assets/ntfy-app-store.png": ("ntfy-app-store.png", "image/png"),
}
SECURITY_HEADERS = (
    ("Cache-Control", "no-store"),
    ("X-Content-Type-Options", "nosniff"),
    ("Referrer-Policy", "no-referrer"),
    (
        "Content-Security-Policy",
        "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
    ),
)
JSON = "application/json"


class HTTPError(Exception):
    pass


def json_body(env):
    if env.get("HTTP_X_PITAKT") != "1":
        raise HTTPError(403)
    try:
        length = int(env.get("CONTENT_LENGTH") or "0")
        content_type = env.get("CONTENT_TYPE", "").split(";", 1)[0].strip().lower()
        if not 0 < length <= 4096 or content_type != JSON:
            raise ValueError
        data = env["wsgi.input"].read(length)
        if len(data) != length:
            raise ValueError
        payload = json.loads(data)
        if not isinstance(payload, dict):
            raise ValueError
    except (ValueError, RecursionError, OSError):
        raise HTTPError(400) from None
    return payload


def request_token(env):
    cookies = SimpleCookie()
    try:
        cookies.load(env.get("HTTP_COOKIE", ""))
    except CookieError:
        return None
    entry = cookies.get(COOKIE)
    return entry.value if entry else None


def session_cookie(token, lifetime, secure):
    cookie = SimpleCookie()
    cookie[COOKIE] = token
    item = cookie[COOKIE]
    item["path"] = "/"
    item["max-age"] = lifetime
    item["httponly"] = True
    item["samesite"] = "Strict"
    item["secure"] = secure
    return "Set-Cookie", item.OutputString()


def create_app(config, snapshot, history=None, notifier=None):
    lock = threading.RLock()
    sessions = {}
    next_login = 0.0
    next_password = 0.0
    history_query = threading.Lock()

    def authenticate(env):
        token = request_token(env)
        now = time.monotonic()
        with lock:
            state = sessions.get(token)
            if state is None or now >= state[0]:
                sessions.pop(token, None)
                raise HTTPError(401)
            if now - state[1] >= 1:
                state[1], state[2] = now, 0
            if state[2] >= 12:
                raise HTTPError(429)
            state[2] += 1
        return token

    def login(env, headers):
        nonlocal next_login
        data = json_body(env)
        now = time.monotonic()
        with lock:
            if now < next_login:
                raise HTTPError(429)
            next_login = now + 2
            if not config.verify(data.get("username"), data.get("password")):
                raise HTTPError(401)
            for key, state in list(sessions.items()):
                if state[0] <= now:
                    del sessions[key]
            sessions.pop(request_token(env), None)
            if len(sessions) >= 32:
                del sessions[next(iter(sessions))]
            token = secrets.token_urlsafe(32)
            lifetime = config.data["session_minutes"] * 60
            sessions[token] = [now + lifetime, now, 0]
        headers.append(session_cookie(token, lifetime, config.data["secure_cookie"]))
        return 200, {"ok": True}

    def live(env, _headers):
        authenticate(env)
        data = snapshot()
        if data is None:
            raise HTTPError(503)
        return 200, {
            "interval": config.data["interval"],
            "data": data,
            "ntfy_test": notifier.status() if notifier is not None else "disabled",
        }

    def test_notification(env, _headers):
        authenticate(env)
        json_body(env)
        if notifier is None:
            raise HTTPError(404)
        if not notifier.submit():
            raise HTTPError(429)
        return 202, {"status": "pending"}

    def historical(env, _headers):
        authenticate(env)
        try:
            values = parse_qs(
                env.get("QUERY_STRING", ""), keep_blank_values=True, max_num_fields=16
            )
        except ValueError:
            raise HTTPError(400) from None
        duration = values.get("range", ["1h"])[0]
        if duration not in ("1h", "24h", "7d", "30d"):
            raise HTTPError(400)
        if history is None:
            return 200, {"enabled": False, "fields": [], "rows": []}
        from sqlite3 import Error

        if not history_query.acquire(blocking=False):
            raise HTTPError(429)
        try:
            return 200, history.query(duration)
        except (OSError, Error):
            raise HTTPError(503) from None
        finally:
            history_query.release()

    def logout(env, headers):
        json_body(env)
        with lock:
            sessions.pop(authenticate(env), None)
        headers.append(session_cookie("", 0, config.data["secure_cookie"]))
        return 200, {"ok": True}

    def password(env, headers):
        nonlocal next_password
        data = json_body(env)
        with lock:
            authenticate(env)
            now = time.monotonic()
            if now < next_password:
                raise HTTPError(429)
            next_password = now + 2
            if not config.verify(config.auth["username"], data.get("current")):
                raise HTTPError(403)
            try:
                digest = hashed(data.get("password"))
            except ValueError:
                raise HTTPError(400) from None
            config.credentials(hash=digest)
            sessions.clear()
        headers.append(session_cookie("", 0, config.data["secure_cookie"]))
        return 200, {"ok": True}

    routes = {
        "/api/login": ("POST", login),
        "/api/live": ("GET", live),
        "/api/history": ("GET", historical),
        "/api/ntfy/test": ("POST", test_notification),
        "/api/logout": ("POST", logout),
        "/api/password": ("POST", password),
    }

    def app(env, start_response):
        headers = list(SECURITY_HEADERS)
        method = env["REQUEST_METHOD"]
        path = env["PATH_INFO"]
        content_type = JSON
        try:
            if path in ASSETS:
                if method not in ("GET", "HEAD"):
                    headers.append(("Allow", "GET, HEAD"))
                    raise HTTPError(405)
                filename, content_type = ASSETS[path]
                data = (STATIC / filename).read_bytes()
                status = 200
            elif path in routes:
                expected, handler = routes[path]
                if method != expected and not (expected == "GET" and method == "HEAD"):
                    headers.append(
                        ("Allow", "GET, HEAD" if expected == "GET" else expected)
                    )
                    raise HTTPError(405)
                status, payload = handler(env, headers)
                data = json.dumps(payload, separators=(",", ":")).encode()
            else:
                raise HTTPError(404)
        except HTTPError as error:
            status = error.args[0]
            data = json.dumps({"error": status}).encode()
        headers.extend(
            (("Content-Type", content_type), ("Content-Length", str(len(data))))
        )
        start_response(f"{status} {HTTPStatus(status).phrase}", headers)
        return [data] if method != "HEAD" else []

    return app

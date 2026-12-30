"""Authenticated local dashboard and bounded JSON endpoints."""

import secrets
import threading
import time
from pathlib import Path

from bottle import Bottle, HTTPError, request, response, static_file

from .config import hashed

STATIC = Path(__file__).with_name("static")
COOKIE = "pitakt_session"


def create_app(config, snapshot, history=None):
    app = Bottle()
    lock = threading.RLock()
    sessions = {}
    next_login = 0.0
    next_password = 0.0
    history_query = threading.Lock()

    @app.hook("after_request")
    def harden():
        response.set_header("Cache-Control", "no-store")
        response.set_header("X-Content-Type-Options", "nosniff")
        response.set_header("Referrer-Policy", "no-referrer")
        response.set_header(
            "Content-Security-Policy",
            "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
        )

    @app.error(400)
    @app.error(401)
    @app.error(403)
    @app.error(404)
    @app.error(429)
    @app.error(503)
    def error_page(error):
        response.content_type = "application/json"
        return '{"error":' + str(error.status_code) + "}"

    def body():
        if request.headers.get("X-PiTakt") != "1":
            raise HTTPError(403)
        if (
            not 0 < request.content_length <= 4096
            or request.content_type != "application/json"
        ):
            raise HTTPError(400)
        data = request.json
        if not isinstance(data, dict):
            raise HTTPError(400)
        return data

    def authenticate():
        token = request.get_cookie(COOKIE)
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

    @app.get("/")
    def index():
        return static_file("index.html", root=str(STATIC))

    @app.get("/assets/<name>")
    def assets(name):
        if name not in ("app.js", "app.css"):
            raise HTTPError(404)
        return static_file(name, root=str(STATIC))

    @app.post("/api/login")
    def login():
        nonlocal next_login
        data = body()
        now = time.monotonic()
        with lock:
            if now < next_login:
                raise HTTPError(429)
            next_login = now + 2
            if not config.verify(data.get("username"), data.get("password")):
                raise HTTPError(401)
            for token in list(sessions):
                if sessions[token][0] <= now:
                    del sessions[token]
            sessions.pop(request.get_cookie(COOKIE), None)
            if len(sessions) >= 32:
                del sessions[next(iter(sessions))]
            token = secrets.token_urlsafe(32)
            lifetime = config.data["session_minutes"] * 60
            sessions[token] = [now + lifetime, now, 0]
        response.set_cookie(
            COOKIE,
            token,
            max_age=lifetime,
            path="/",
            httponly=True,
            secure=config.data["secure_cookie"],
            samesite="strict",
        )
        return {"ok": True}

    @app.get("/api/live")
    def live():
        authenticate()
        data = snapshot()
        if data is None:
            raise HTTPError(503)
        return {"interval": config.data["interval"], "data": data}

    @app.get("/api/history")
    def historical():
        authenticate()
        duration = request.query.get("range", "1h")
        if duration not in ("1h", "24h", "7d", "30d"):
            raise HTTPError(400)
        if history is None:
            return {"enabled": False, "fields": [], "rows": []}
        from sqlite3 import Error

        if not history_query.acquire(blocking=False):
            raise HTTPError(429)
        try:
            return history.query(duration)
        except (OSError, Error):
            raise HTTPError(503) from None
        finally:
            history_query.release()

    @app.post("/api/logout")
    def logout():
        body()
        with lock:
            sessions.pop(authenticate(), None)
        response.delete_cookie(COOKIE, path="/")
        return {"ok": True}

    @app.post("/api/password")
    def password():
        nonlocal next_password
        data = body()
        with lock:
            authenticate()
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
        response.delete_cookie(COOKIE, path="/")
        return {"ok": True}

    return app

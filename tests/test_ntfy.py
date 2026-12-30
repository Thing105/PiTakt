import ssl
from copy import deepcopy
from http.server import BaseHTTPRequestHandler, HTTPServer
from threading import Event, Thread
from unittest.mock import MagicMock, patch

import pytest
from webtest import TestApp as Client

from pitakt.alerts import AlertRules
from pitakt.config import DEFAULTS, Config, validate
from pitakt.ntfy import MAX_PENDING, TEST_MESSAGE, Notifier
from pitakt.web import create_app

PASSWORD = "example-test-password"
HEADERS = {"X-PiTakt": "1"}


def test_https_bearer_header_and_fixed_body():
    config = dict(
        DEFAULTS["ntfy"], topic="example", server="https://notify.example.test/push"
    )
    notifier = Notifier(config, "tk_example_test")
    with patch("http.client.HTTPSConnection") as factory:
        conn = factory.return_value
        conn.getresponse.return_value.__enter__.return_value = MagicMock(status=204)
        assert notifier.post(TEST_MESSAGE) == 204
        args, kwargs = factory.call_args
        assert args == ("notify.example.test", None)
        assert kwargs["timeout"] == 3
        assert kwargs["context"].verify_mode == ssl.CERT_REQUIRED
        assert kwargs["context"].check_hostname
        conn.request.assert_called_once_with(
            "POST",
            "/push/example",
            body=TEST_MESSAGE,
            headers={
                "Content-Type": "text/plain; charset=utf-8",
                "Priority": "3",
                "Authorization": "Bearer tk_example_test",
            },
        )
        conn.close.assert_called_once()


@pytest.mark.parametrize(
    "statuses, final", [([503, 204], "sent"), ([302], "failed"), ([401], "failed")]
)
def test_local_delivery_retries_and_redirects(statuses, final):
    seen = []

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            message = self.rfile.read(int(self.headers["Content-Length"]))
            seen.append((self.path, self.headers["Priority"], message))
            self.send_response(statuses[len(seen) - 1])
            self.send_header("Location", "https://unexpected.example.test/")
            self.end_headers()

        def log_message(self, *_):
            pass

    with HTTPServer(("127.0.0.1", 0), Handler) as server:
        listener = Thread(target=server.serve_forever)
        listener.start()
        config = dict(
            DEFAULTS["ntfy"],
            topic="example",
            retries=1,
            priority=4,
            server=f"http://127.0.0.1:{server.server_port}",
        )
        notifier = Notifier(config, "")
        try:
            assert notifier.submit()
            assert not notifier.submit()
            if worker := notifier.worker:
                worker.join(timeout=5)
            assert notifier.status() == final
            assert seen == [("/example", "4", TEST_MESSAGE)] * len(statuses)
        finally:
            notifier.close()
            server.shutdown()
            listener.join()


def test_http_requires_literal_loopback_and_no_token():
    config = deepcopy(DEFAULTS)
    config["ntfy"].update(server="http://127.0.0.1:8080", enabled=True, topic="test")
    validate(config)
    with pytest.raises(ValueError):
        Notifier(config["ntfy"], "tk_example_test")
    config["ntfy"]["server"] = "http://notify.example.test"
    with pytest.raises(ValueError):
        validate(config)


def test_ntfy_api_needs_session_and_csrf_and_never_returns_destination(tmp_path):
    cfg = Config.create(tmp_path, "operator", PASSWORD)
    notifier = MagicMock()
    notifier.status.return_value = "idle"
    notifier.submit.side_effect = [True, False]
    client = Client(create_app(cfg, lambda: {"cpu": 10}, notifier=notifier))
    client.post_json("/api/ntfy/test", {}, headers=HEADERS, status=401)
    client.post_json(
        "/api/login", {"username": "operator", "password": PASSWORD}, headers=HEADERS
    )
    client.post_json("/api/ntfy/test", {}, status=403)
    assert client.post_json("/api/ntfy/test", {}, headers=HEADERS, status=202).json == {
        "status": "pending"
    }
    client.post_json("/api/ntfy/test", {}, headers=HEADERS, status=429)
    assert client.get("/api/live").json == {
        "data": {"cpu": 10},
        "interval": 5,
        "ntfy_test": "idle",
    }
    assert notifier.submit.call_count == 2


def test_disabled_endpoint_does_not_send(tmp_path):
    cfg = Config.create(tmp_path, "operator", PASSWORD)
    client = Client(create_app(cfg, lambda: {"cpu": 10}))
    client.post_json(
        "/api/login", {"username": "operator", "password": PASSWORD}, headers=HEADERS
    )
    client.post_json("/api/ntfy/test", {}, headers=HEADERS, status=404)
    assert client.get("/api/live").json["ntfy_test"] == "disabled"


@pytest.mark.parametrize("opening_code", [204, 401])
def test_rule_dispatch_and_recovery_only_after_delivery(opening_code):
    settings = dict(DEFAULTS["ntfy"], topic="example", retries=0)
    rules = AlertRules({"ram": DEFAULTS["rules"]["ram"]}, recovery=True, interval=5)
    notifier = Notifier(settings, "")
    with patch.object(notifier, "post", side_effect=[opening_code, 204]) as post:
        try:
            (opening,) = rules.evaluate({"ram": 95, "host": "private-host"}, 0)
            (recovery,) = rules.evaluate({"ram": 70, "host": "private-host"}, 5)
            assert notifier.submit_alert(opening)
            assert notifier.submit_alert(recovery)
            if worker := notifier.worker:
                worker.join(timeout=3)
            messages = [call.args[0] for call in post.call_args_list]
            assert messages == (
                [
                    b"PiTakt: Memory utilization alert.",
                    b"PiTakt: Memory utilization cleared.",
                ]
                if opening_code == 204
                else [b"PiTakt: Memory utilization alert."]
            )
        finally:
            notifier.close()


def test_slow_ntfy_keeps_queue_bounded():
    settings = dict(DEFAULTS["ntfy"], topic="example")
    notifier = Notifier(settings, "")
    rules = AlertRules({"ram": DEFAULTS["rules"]["ram"]}, recovery=True, interval=5)
    (opening,) = rules.evaluate({"ram": 95}, 0)
    started = Event()
    release = Event()

    def blocked(_message):
        started.set()
        release.wait(5)
        return 204

    with patch.object(notifier, "post", side_effect=blocked):
        try:
            assert notifier.submit_alert(opening)
            assert started.wait(2)
            for _ in range(MAX_PENDING):
                assert notifier.submit_alert(opening)
            assert not notifier.submit_alert(opening)
            assert not notifier.submit()
            assert len(notifier.pending) == MAX_PENDING
        finally:
            release.set()
            notifier.close()


def test_untrusted_certificate_is_not_retried():
    settings = dict(DEFAULTS["ntfy"], topic="example", retries=3)
    notifier = Notifier(settings, "")
    with patch.object(
        notifier, "post", side_effect=ssl.SSLCertVerificationError
    ) as post:
        assert not notifier.deliver(TEST_MESSAGE)
    post.assert_called_once_with(TEST_MESSAGE)

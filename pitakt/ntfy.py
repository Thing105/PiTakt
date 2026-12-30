"""Bounded background delivery of ntfy alerts and test messages."""

import logging
import os
import threading
import time
from collections import deque
from urllib.parse import urlsplit

LOGGER = logging.getLogger(__name__)
TEST_MESSAGE = b"This is a test notification from PiTakt."
MAX_PENDING = 8
ALERT_LABELS = {
    "temperature": "CPU temperature warning",
    "critical": "Critical CPU temperature",
    "cpu": "CPU utilization",
    "ram": "Memory utilization",
    "swap": "Swap utilization",
    "disk": "Storage utilization",
    "voltage": "Undervoltage",
    "throttle": "Firmware throttling",
}


def tls_context():
    import ssl

    paths = ssl.get_default_verify_paths()
    custom_file = os.environ.get(paths.openssl_cafile_env)
    custom_dir = os.environ.get(paths.openssl_capath_env)
    if custom_file or custom_dir:
        return ssl.create_default_context(cafile=custom_file, capath=custom_dir)
    if paths.capath:
        # A hashed directory loads each required issuer on demand.
        with os.scandir(paths.capath) as entries:
            if any(entry.name.endswith(".0") for entry in entries):
                return ssl.create_default_context(capath=paths.capath)
    return ssl.create_default_context()


class AlertDelivery:
    __slots__ = ("label", "delivered")

    def __init__(self, label):
        self.label = label
        self.delivered = False


class Notifier:
    def __init__(self, config, token):
        server = urlsplit(config["server"])
        self.server = server
        self.path = server.path.rstrip("/") + "/" + config["topic"]
        self.headers = {
            "Content-Type": "text/plain; charset=utf-8",
            "Priority": str(config["priority"]),
        }
        if token:
            if server.scheme != "https":
                raise ValueError("An ntfy access token requires HTTPS.")
            self.headers["Authorization"] = "Bearer " + token
        self.retries = config["retries"]
        self.stop = threading.Event()
        self.lock = threading.Lock()
        self.worker = None
        self.state = "idle"
        self.next_test = 0.0
        self.pending = deque()
        self.episodes = {}

    def status(self):
        with self.lock:
            return self.state

    def submit(self):
        with self.lock:
            now = time.monotonic()
            if (
                self.state == "pending"
                or now < self.next_test
                or not self.enqueue(None, False)
            ):
                return False
            self.state = "pending"
            self.next_test = now + 30
            return True

    def submit_alert(self, event):
        with self.lock:
            if event.recovered:
                delivery = self.episodes.pop(event.rule, None)
                return delivery is not None and self.enqueue(delivery, True)
            label = ALERT_LABELS.get(event.rule)
            if label is None:
                return False
            delivery = AlertDelivery(label)
            if not self.enqueue(delivery, False):
                self.episodes.pop(event.rule, None)
                return False
            self.episodes[event.rule] = delivery
            return True

    def enqueue(self, delivery, recovered):
        """Add a delivery while the caller holds self.lock."""
        if self.stop.is_set() or len(self.pending) >= MAX_PENDING:
            return False
        self.pending.append((delivery, recovered))
        if self.worker is None:
            self.worker = threading.Thread(
                target=self.drain, name="pitakt-ntfy", daemon=True
            )
            try:
                self.worker.start()
            except RuntimeError:
                self.worker = None
                self.pending.pop()
                return False
        return True

    def drain(self):
        while True:
            with self.lock:
                if self.stop.is_set() or not self.pending:
                    self.worker = None
                    return
                delivery, recovered = self.pending.popleft()
            if delivery is None:
                sent = self.deliver(TEST_MESSAGE)
                with self.lock:
                    self.state = "sent" if sent else "failed"
            elif recovered:
                if delivery.delivered:
                    self.deliver(f"PiTakt: {delivery.label} cleared.".encode())
            else:
                delivery.delivered = self.deliver(
                    f"PiTakt: {delivery.label} alert.".encode()
                )

    def deliver(self, message):
        from http.client import HTTPException
        from ssl import SSLCertVerificationError

        for attempt in range(self.retries + 1):
            if self.stop.is_set():
                break
            try:
                code = self.post(message)
            except SSLCertVerificationError:
                break
            except (OSError, HTTPException):
                code = 0
            if 200 <= code < 300:
                return True
            retryable = code in (0, 408, 429) or 500 <= code < 600
            if not retryable or attempt == self.retries or self.stop.wait(2**attempt):
                break
        if not self.stop.is_set():
            LOGGER.warning("PiTakt could not deliver an ntfy notification.")
        return False

    def post(self, message):
        from http.client import HTTPConnection, HTTPSConnection

        if self.server.scheme == "https":
            conn = HTTPSConnection(
                self.server.hostname, self.server.port, timeout=3, context=tls_context()
            )
        else:
            conn = HTTPConnection(self.server.hostname, self.server.port, timeout=3)
        try:
            conn.request("POST", self.path, body=message, headers=self.headers)
            with conn.getresponse() as result:
                return result.status
        finally:
            conn.close()

    def close(self):
        with self.lock:
            self.stop.set()
            self.pending.clear()
            worker = self.worker
        if worker is not None:
            worker.join(timeout=3)

"""Check the installed dashboard and sample process resource use."""

import os
import socket
import subprocess
import tempfile
import time
from pathlib import Path

import psutil
from playwright.sync_api import expect, sync_playwright

from pitakt.config import Config, save


def measure(proc, seconds=15):
    start = time.monotonic()
    cpu_start = sum(proc.cpu_times()[:2])
    peak_rss = 0
    while time.monotonic() - start < seconds:
        peak_rss = max(peak_rss, proc.memory_info().rss)
        time.sleep(0.5)
    elapsed = time.monotonic() - start
    cpu = 100 * (sum(proc.cpu_times()[:2]) - cpu_start) / elapsed
    return f"{peak_rss / 2**20:.1f} MiB RSS, {cpu:.2f}% of one CPU"


def main():
    with tempfile.TemporaryDirectory() as tmp, socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        sock.close()
        cfg = Config.create(Path(tmp), "operator", "example-smoke-password")
        save(cfg.file, dict(cfg.data, port=port))
        url = f"http://127.0.0.1:{port}/"
        process = subprocess.Popen(
            ["pitakt", "--data-dir", tmp, "serve"],
            cwd=tmp,
            env={**os.environ, "PYTHONUNBUFFERED": "1"},
        )
        try:
            with sync_playwright() as pw:
                browser = pw.chromium.launch()
                page = browser.new_page(
                    viewport={"width": 1280, "height": 900}, color_scheme="light"
                )
                errors = []
                remote = []
                page.on("pageerror", lambda e: errors.append(str(e)))
                page.on(
                    "request",
                    lambda r: (
                        remote.append(r.url) if not r.url.startswith(url) else None
                    ),
                )
                for _ in range(50):
                    if process.poll() is not None:
                        raise RuntimeError("Server exited during startup")
                    try:
                        with socket.create_connection(("127.0.0.1", port), timeout=0.1):
                            break
                    except OSError:
                        time.sleep(0.1)
                proc = psutil.Process(process.pid)
                print("Idle:", measure(proc), flush=True)
                page.goto(url)
                expect(page.get_by_role("heading", name="Sign in")).to_be_visible()
                page.get_by_label("Username").fill("operator")
                page.get_by_label("Password", exact=True).fill("example-smoke-password")
                page.get_by_role("button", name="Sign in").click()
                expect(
                    page.get_by_role("heading", name="System overview")
                ).to_be_visible()
                expect(page.locator("#status")).to_contain_text("Updated")
                expect(page.locator("#tasks tr")).to_have_count(5)
                page.select_option("#ranking", "ram")
                expect(page.locator("#tasks tr")).to_have_count(5)
                print("Visible dashboard:", measure(proc), flush=True)
                page.set_viewport_size({"width": 360, "height": 800})
                assert page.evaluate(
                    "document.documentElement.scrollWidth <= innerWidth"
                )
                page.get_by_role("button", name="Dark mode").click()
                expect(page.locator("html")).to_have_attribute("data-theme", "dark")
                page.get_by_role("button", name="Sign out").click()
                expect(page.get_by_role("heading", name="Sign in")).to_be_visible()
                assert not errors, errors
                assert not remote, remote
                browser.close()
        finally:
            process.terminate()
            process.wait(timeout=5)


if __name__ == "__main__":
    main()

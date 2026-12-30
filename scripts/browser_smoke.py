"""Check the installed dashboard and sample process resource use."""

import argparse
import os
import socket
import subprocess
import tempfile
import time
from pathlib import Path

import psutil
from playwright.sync_api import expect, sync_playwright

from pitakt.config import FIELDS, Config, save
from pitakt.history import History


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
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--history", action="store_true")
    parser.add_argument(
        "--quick", action="store_true", help="Skip the two performance windows."
    )
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as tmp, socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        sock.close()
        cfg = Config.create(Path(tmp), "operator", "example-smoke-password")
        if args.history:
            cfg.data["history"].update(enabled=True, fields=["cpu", "ram"])
            recorder = History(Path(tmp), cfg.data["history"])
            now = int(time.time())
            for offset, value in ((360, 20), (300, 65), (240, 40)):
                data = dict.fromkeys(FIELDS, None) | {
                    "time": now - offset,
                    "cpu": value,
                    "ram": value + 5,
                }
                recorder.sample(data, 360 - offset)
            assert recorder.flush(now)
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
                if not args.quick:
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
                if not args.quick:
                    print("Visible dashboard:", measure(proc), flush=True)
                assert not any(
                    "/api/history" in name
                    for name in page.evaluate(
                        "performance.getEntriesByType('resource').map(e => e.name)"
                    )
                )
                page.locator("#history summary").click()
                if args.history:
                    expect(
                        page.get_by_role("img", name="CPU history over 1 hour")
                    ).to_be_visible()
                    expect(page.locator("#history-status")).to_contain_text("Min 20.0%")
                    page.get_by_label("Metric").select_option("ram")
                    expect(
                        page.get_by_role("img", name="Memory history over 1 hour")
                    ).to_be_visible()
                    for period, label in (
                        ("24h", "24 hours"),
                        ("7d", "7 days"),
                        ("30d", "30 days"),
                    ):
                        page.get_by_label("Range").select_option(period)
                        expect(
                            page.get_by_role("img", name=f"Memory history over {label}")
                        ).to_be_visible()
                    page.route(
                        "**/api/history?*", lambda route: route.fulfill(status=503)
                    )
                    page.get_by_role("button", name="Refresh").click()
                    expect(page.locator("#history-status")).to_contain_text(
                        "temporarily unavailable"
                    )
                    expect(page.locator("#history-chart")).to_be_hidden()
                    page.unroute("**/api/history?*")
                    page.get_by_role("button", name="Refresh").click()
                    expect(
                        page.get_by_role("img", name="Memory history over 30 days")
                    ).to_be_visible()
                    assert page.locator("#history-chart").evaluate(
                        "(canvas) => canvas.getContext('2d').getImageData(0, 0, canvas.width, canvas.height)"
                        ".data.some((value, i) => i % 4 === 3 && value > 0)"
                    )
                    page.route(
                        "**/api/history?*",
                        lambda route: route.fulfill(
                            json={
                                "enabled": True,
                                "fields": ["cpu", "ram"],
                                "rows": [],
                                "start": 1,
                                "end": 100,
                                "bucket_seconds": 1,
                            }
                        ),
                    )
                    page.get_by_role("button", name="Refresh").click()
                    expect(page.locator("#history-status")).to_contain_text(
                        "No recorded values"
                    )
                    expect(page.locator("#history-chart")).to_be_hidden()
                    page.unroute("**/api/history?*")
                    page.get_by_role("button", name="Refresh").click()
                    expect(
                        page.get_by_role("img", name="Memory history over 30 days")
                    ).to_be_visible()
                else:
                    expect(page.locator("#history-status")).to_contain_text(
                        "History recording is off"
                    )
                    expect(page.locator("#history-controls")).to_be_hidden()
                page.set_viewport_size({"width": 360, "height": 800})
                assert page.evaluate(
                    "document.documentElement.scrollWidth <= innerWidth"
                )
                page.get_by_role("button", name="Dark mode").click()
                expect(page.locator("html")).to_have_attribute("data-theme", "dark")
                if args.history:
                    expect(
                        page.get_by_role("img", name="Memory history over 30 days")
                    ).to_be_visible()
                page.get_by_role("button", name="Sign out").click()
                expect(page.get_by_role("heading", name="Sign in")).to_be_visible()
                assert not errors, errors
                assert not remote, remote
                browser.close()
                print(
                    "Browser checks passed with history "
                    + ("on." if args.history else "off."),
                    flush=True,
                )
        finally:
            process.terminate()
            process.wait(timeout=5)


if __name__ == "__main__":
    main()

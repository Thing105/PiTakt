"""Check the installed dashboard and sample process resource use."""

import argparse
import os
import re
import socket
import sqlite3
import subprocess
import tempfile
import time
from pathlib import Path

from history_smoke import local_ntfy, proc_memory
from playwright.sync_api import expect, sync_playwright

from pitakt.config import FIELDS, Config, save
from pitakt.history import History
from pitakt.linux_metrics import CLOCK_TICKS, parse_task_stat


def measure(pid, seconds=15):
    start = time.monotonic()
    stat = Path(f"/proc/{pid}/stat")
    cpu_start = parse_task_stat(stat.read_text())[1]
    peak_rss = 0
    while time.monotonic() - start < seconds:
        peak_rss = max(peak_rss, proc_memory(pid)[0])
        time.sleep(0.5)
    elapsed = time.monotonic() - start
    cpu = (
        100
        * (parse_task_stat(stat.read_text())[1] - cpu_start)
        / (elapsed * CLOCK_TICKS)
    )
    return f"{peak_rss / 1024:.1f} MiB RSS, {cpu:.2f}% of one CPU"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--history", action="store_true")
    parser.add_argument("--ntfy", action="store_true")
    parser.add_argument(
        "--screenshots",
        type=Path,
        help="Optional directory for desktop and mobile previews.",
    )
    parser.add_argument(
        "--native-bin", type=Path, help="Run the compiled backend instead of Python."
    )
    parser.add_argument(
        "--quick", action="store_true", help="Skip the two performance windows."
    )
    args = parser.parse_args()
    from contextlib import ExitStack

    with ExitStack() as stack:
        tmp = stack.enter_context(tempfile.TemporaryDirectory())
        sock = stack.enter_context(socket.socket())
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        sock.close()
        cfg = Config.create(Path(tmp), "operator", "example-smoke-password")
        cfg.data["interval"] = 1
        cfg.data["top"] = 10
        alert_tests = []
        webhook_tests = []
        if args.ntfy:
            notify_port, delivered = stack.enter_context(
                local_ntfy(alert_tests=alert_tests, webhook_tests=webhook_tests)
            )
            cfg.data["ntfy"].update(
                enabled=True, server=f"http://127.0.0.1:{notify_port}", topic="test"
            )
            if args.native_bin:
                cfg.data["ntfy"]["automatic"] = True
                for key, rule in cfg.data["rules"].items():
                    rule["enabled"] = key in ("cpu", "ram")
        if args.history:
            cfg.data["history"].update(
                enabled=True, fields=["cpu", "ram", "temperature"]
            )
            recorder = History(Path(tmp), cfg.data["history"])
            now = int(time.time())
            for offset, value in ((360, 20), (300, 65), (240, 40)):
                data = dict.fromkeys(FIELDS, None) | {
                    "time": now - offset,
                    "cpu": value,
                    "ram": value + 5,
                    "temperature": value + 10,
                }
                recorder.sample(data, 360 - offset)
            assert recorder.flush(now)
            if args.native_bin:
                with sqlite3.connect(Path(tmp) / "history.sqlite") as db:
                    db.execute(
                        "CREATE TABLE core_samples (ts INTEGER PRIMARY KEY, readings BLOB NOT NULL)"
                    )
                    db.execute(
                        "INSERT INTO core_samples VALUES (?, ?)",
                        (now - 300, b"[6, 14, 33, 95]"),
                    )
                    db.execute(
                        "CREATE TABLE cpu_frequency (ts INTEGER PRIMARY KEY, mhz REAL NOT NULL)"
                    )
                    db.executemany(
                        "INSERT INTO cpu_frequency VALUES (?,?)",
                        [(now - 360, 1800), (now - 300, 1500)],
                    )
                    db.execute(
                        "CREATE TABLE throttle_events (ts INTEGER PRIMARY KEY, active INTEGER)"
                    )
                    db.executemany(
                        "INSERT INTO throttle_events VALUES (?,?)",
                        [(now - 350, 1), (now - 260, 0)],
                    )
        save(cfg.file, dict(cfg.data, port=port))
        url = f"http://127.0.0.1:{port}/"
        command = ["pitakt", "--data-dir", tmp, "serve"]
        if args.native_bin:
            assets = Path(__file__).resolve().parents[1] / "pitakt" / "static"
            command = [
                str(args.native_bin.resolve()),
                "--data-dir",
                tmp,
                "--assets-dir",
                str(assets),
            ]
        process = subprocess.Popen(
            command,
            cwd=tmp,
            env={**os.environ, "PYTHONUNBUFFERED": "1"},
        )
        try:
            with sync_playwright() as pw:
                browser = pw.chromium.launch()
                page = browser.new_page(
                    viewport={"width": 1280, "height": 900}, color_scheme="light"
                )
                page.add_init_script("""
                    const fillText = CanvasRenderingContext2D.prototype.fillText;
                    CanvasRenderingContext2D.prototype.fillText = function(text,x,y,...rest) {
                      if (x === 0 && y === 15) this.canvas.dataset.testAxisMax = text;
                      return fillText.call(this,text,x,y,...rest);
                    };
                """)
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
                if not args.quick:
                    print("Idle:", measure(process.pid), flush=True)
                if args.native_bin:

                    def monitor_zero_rates(route):
                        response = route.fetch()
                        if not response.ok:
                            route.fulfill(response=response)
                            return
                        payload = response.json()
                        payload["data"].update(
                            download=0,
                            upload=0,
                            disk=25,
                            cores=[18, 54, 91, 32],
                            storage={
                                "free": 3 << 30,
                                "used": 1 << 30,
                                "total": 4 << 30,
                                "mount": "/",
                            },
                        )
                        route.fulfill(response=response, json=payload)

                    page.route("**/api/live", monitor_zero_rates)
                page.goto(url)
                expect(page.get_by_role("heading", name="Sign in")).to_be_visible()
                expect(page.locator("#login")).to_have_attribute("method", "post")
                expect(page.locator("#login-username")).to_have_attribute(
                    "autocomplete", "username"
                )
                expect(page.locator("#login-password")).to_have_attribute(
                    "autocomplete", "current-password"
                )
                page.get_by_label("Username", exact=True).fill("operator")
                page.get_by_label("Password", exact=True).fill("example-smoke-password")
                page.get_by_role("button", name="Sign in").click()
                expect(
                    page.get_by_role("heading", name="System overview")
                ).to_be_visible()
                expect(page.locator("#status")).to_contain_text("Updated")
                if args.native_bin:
                    storage = page.locator('.metric[data-metric="disk"]')
                    expect(storage.locator(".metric-toggle .meta")).to_have_text(
                        "1.0 GiB used · 3.0 GiB free of 4.0 GiB"
                    )
                    expect(storage.locator("progress")).to_have_attribute("value", "25")
                    rates = page.locator('.metric[data-metric="network"] .value')
                    expect(rates).to_have_text("↓ 0 B/s ↑ 0 B/s")
                    expect(
                        page.locator(
                            '.metric[data-metric="network"] .metric-toggle .meta'
                        )
                    ).to_have_text("↓ Download · ↑ Upload")
                expect(page).to_have_title(re.compile(r"^PiTakt - Monitor - .+"))
                expect(page.locator("#details .icon.package")).to_be_visible()
                assert page.request.get(url + "assets/pitakt-icon.png").ok
                expect(page.locator("link[rel=icon]")).to_have_attribute(
                    "href", "/assets/pitakt-icon.png"
                )
                assert (
                    page.locator(".brand-mark").evaluate("(img) => img.naturalWidth")
                    == 128
                )
                expect(page.locator("#services-panel")).to_be_visible()
                expect(page.locator("#services")).to_contain_text(
                    "No watched services."
                )
                expect(
                    page.locator("#core-panel .core-meter").first.locator("span")
                ).to_have_count(12)
                assert (
                    len(
                        set(
                            page.locator("#cards .metric:not([hidden])").evaluate_all(
                                "(cards) => cards.map(c => c.getBoundingClientRect().height)"
                            )
                        )
                    )
                    == 1
                )
                if args.ntfy:
                    if args.native_bin:
                        expect(
                            page.locator('.metric[data-metric="cpu"] .value')
                        ).to_have_text(re.compile(r"\d+(?:\.\d+)?%"))
                        cpu_badge = page.locator('.threshold-badge[data-rule="cpu"]')
                        expect(cpu_badge).to_have_text("90%")
                        expect(cpu_badge).to_have_attribute("data-delivery", "on")
                        expect(cpu_badge.locator(".icon.alerts")).to_be_visible()
                    page.get_by_role("link", name="Alerts", exact=True).click()
                    if args.native_bin:
                        for store in ("google", "apple"):
                            code = page.locator(f"#store-{store} img")
                            expect(code).to_be_visible()
                            assert (
                                code.evaluate(
                                    "(image) => image.decode().then(() => image.naturalWidth)"
                                )
                                > 100
                            )
                        expect(page.get_by_label("Topic")).to_have_value("test")
                        page.get_by_label("Default priority").select_option("4")
                        page.get_by_role("button", name="Save connection").click()
                        expect(page.locator("#ntfy-config-status")).to_contain_text(
                            "ntfy connection saved."
                        )
                        page.get_by_role("button", name="Test enabled alerts").click()
                        expect(page.locator("#ntfy-status")).to_contain_text(
                            "2 of 2 test alerts accepted by ntfy.", timeout=12_000
                        )
                        assert len(alert_tests) == 2
                        for label, message in zip(
                            ("CPU", "Memory"), alert_tests, strict=True
                        ):
                            assert re.fullmatch(
                                rf"\[TEST\] PiTakt: {label} utilization alert\. Current value: \d+\.\d%\.",
                                message.decode(),
                            ), message.decode()
                        page.get_by_role("tab", name="Custom API").click()
                        webhook_form = page.locator("#webhook-settings")
                        webhook_form.get_by_label("Enable custom API").check()
                        webhook_form.get_by_label("Endpoint URL").fill(
                            f"http://127.0.0.1:{notify_port}/webhook"
                        )
                        webhook_form.get_by_label("HTTP method").select_option("PUT")
                        webhook_form.get_by_role(
                            "button", name="Save connection"
                        ).click()
                        expect(page.locator("#webhook-config-status")).to_have_text(
                            "Custom API connection saved."
                        )
                        page.get_by_role(
                            "button", name="Send test notification"
                        ).click()
                        expect(page.locator("#webhook-status")).to_have_text(
                            "Test notification sent."
                        )
                        assert (
                            len(webhook_tests) == 1 and webhook_tests[0]["test"] is True
                        )
                        page.get_by_role("tab", name="ntfy").click()
                        expect(page.get_by_label("Enable ntfy")).to_be_checked()
                        page.get_by_label("Enable ntfy").uncheck()
                        page.get_by_role("button", name="Save connection").click()
                        expect(page.locator("#ntfy-config-status")).to_contain_text(
                            "ntfy disabled."
                        )
                        page.get_by_role("tab", name="Custom API").click()
                        expect(
                            webhook_form.get_by_label("Enable custom API")
                        ).to_be_checked()
                        webhook_form.get_by_label("Enable custom API").uncheck()
                        webhook_form.get_by_role(
                            "button", name="Save connection"
                        ).click()
                        expect(page.locator("#webhook-config-status")).to_have_text(
                            "Custom API disabled."
                        )
                    else:
                        page.get_by_role(
                            "button", name="Send test notification"
                        ).click()
                        assert delivered.wait(5)
                        expect(page.locator("#ntfy-status")).to_contain_text(
                            "Test notification sent.", timeout=12_000
                        )
                    page.get_by_role("link", name="Monitor", exact=True).click()
                    if args.native_bin:
                        expect(cpu_badge).to_have_attribute("data-delivery", "off")
                expect(
                    page.get_by_role("heading", name="Top processes")
                ).to_be_visible()
                expect(page.locator("#tasks tr")).to_have_count(5)
                page.select_option("#ranking", "ram")
                page.select_option("#top-count", "10")
                expect(page.locator("#tasks tr")).to_have_count(10)
                if not args.quick:
                    print("Visible dashboard:", measure(process.pid), flush=True)
                assert not any(
                    "/api/history?" in name
                    for name in page.evaluate(
                        "performance.getEntriesByType('resource').map(e => e.name)"
                    )
                )
                cpu_card = page.locator(".metric[data-metric=cpu]")
                cpu_toggle = cpu_card.locator("button")
                cpu_card.click(position={"x": 4, "y": 4})
                expect(cpu_toggle).to_have_attribute("aria-expanded", "true")
                cpu_toggle.press("Space")
                expect(cpu_toggle).to_have_attribute("aria-expanded", "false")
                cpu_card.click(position={"x": 4, "y": 4})
                page.locator(".metric[data-metric=ram] button").click()
                meters = page.locator("#core-panel .core-meter")
                if args.native_bin:
                    expect(meters).to_have_count(4)
                assert meters.first.bounding_box()["height"] >= 100
                assert page.evaluate("""() => {
                    const scrollers = [document.documentElement, ...document.querySelectorAll(
                        ".history-scroll, .table-wrap, #interfaces, #services"
                    )];
                    return scrollers.every(element => {
                        const style = getComputedStyle(element);
                        return style.scrollbarWidth === "thin"
                            && style.scrollbarColor.endsWith("rgba(0, 0, 0, 0)");
                    });
                }""")
                meters.first.click()
                expect(page.locator("#core-panel button")).to_have_attribute(
                    "aria-expanded", "true"
                )
                expect(
                    page.get_by_role("img", name="CPU chart", exact=True)
                ).to_be_visible(timeout=5000)
                if args.ntfy and args.native_bin:
                    expect(cpu_badge).to_be_visible()
                expect(
                    page.get_by_role("img", name="Memory chart", exact=True)
                ).to_be_visible()
                core_cards = page.locator("#card-chart-cores .core-chart")
                expect(core_cards).to_have_count(
                    page.locator("#core-panel .core").count()
                )
                core = page.get_by_role("img", name="Core 0 chart", exact=True)
                expect(core).to_be_visible(timeout=5000)
                core.press("ArrowRight")
                expect(core_cards.first.locator(".chart-readout")).to_contain_text(
                    "Core 0 ·"
                )
                assert page.locator("#core-panel").evaluate("""element => {
                    const cores = element.getBoundingClientRect();
                    const details = element.nextElementSibling.getBoundingClientRect();
                    return cores.right < details.left && cores.height === details.height;
                }""")
                cpu = page.get_by_role("img", name="CPU chart", exact=True)
                cpu.click()
                expect(cpu_toggle).to_have_attribute("aria-expanded", "true")
                cpu.focus()
                cpu.press("ArrowRight")
                expect(page.locator("#card-chart-cpu .chart-readout")).to_contain_text(
                    "CPU ·"
                )
                if args.screenshots:
                    args.screenshots.mkdir(parents=True, exist_ok=True)
                    page.screenshot(
                        path=args.screenshots / "dashboard-desktop.png", full_page=True
                    )
                if args.native_bin:
                    service = "process-smoke.service"

                    def process_fixture(route):
                        response = route.fetch()
                        if not response.ok:
                            route.fulfill(response=response)
                            return
                        data = response.json()
                        if data.get("rows"):
                            entry = data["rows"][0]
                            entry["name"] = "Very long process name " * 8
                            entry["service"] = service
                            entry["watched"] = (
                                service
                                if service in (data["watched_services"] or [])
                                else ""
                            )
                        route.fulfill(response=response, json=data)

                    def lookup_fixture(route):
                        response = route.fetch(url=url + "api/settings")
                        if not response.ok:
                            route.fulfill(response=response)
                            return
                        saved = response.json()["settings"]["services"] or []
                        route.fulfill(
                            json={"unit": service, "watched": service in saved}
                        )

                    page.route("**/api/processes?*", process_fixture)
                    page.route("**/api/services/process?*", lookup_fixture)
                    page.get_by_role("link", name="All processes", exact=True).click()
                    expect(page.locator("#process-total")).to_contain_text("processes")
                    assert 0 < page.locator("#process-list tr").count() <= 25
                    expect(page.locator("#service-choice")).to_have_count(0)
                    desktop = page.viewport_size
                    for viewport in (desktop, {"width": 360, "height": 640}):
                        page.set_viewport_size(viewport)
                        scroller = page.locator("#process-table-scroll")
                        header = scroller.locator("th").first
                        footer = page.locator("#view-processes footer")
                        scroller.evaluate("(region) => { region.scrollTop = 0; }")
                        initial_y = header.bounding_box()["y"]
                        assert (
                            scroller.evaluate(
                                "(region) => { region.scrollTop = region.scrollHeight; return region.scrollTop; }"
                            )
                            > 0
                        )
                        assert header.bounding_box()["y"] == initial_y
                        expect(footer).to_be_in_viewport(ratio=1)
                        assert page.evaluate("document.scrollingElement.scrollTop") == 0
                        scroller.evaluate("(region) => { region.scrollTop = 0; }")
                    page.set_viewport_size(desktop)
                    long_name = page.locator("#process-list .process-name").first
                    long_name.click()
                    expect(page.get_by_role("tooltip")).to_contain_text(
                        "Very long process name"
                    )
                    page.keyboard.press("Escape")
                    expect(page.get_by_role("tooltip")).to_be_hidden()
                    watch = page.locator("#process-list .watch-process").first
                    expect(watch).to_have_text("")
                    expect(watch.locator(".icon.glasses")).to_be_visible()
                    expect(watch).to_have_accessible_name(re.compile(r"^Watch "))
                    expect(watch).to_have_attribute("aria-pressed", "false")
                    watch.click()
                    expect(page.locator("#watch-status")).to_contain_text(
                        "Watching process-smoke.service"
                    )
                    expect(watch).to_have_attribute("aria-pressed", "true")
                    expect(watch).to_have_accessible_name(re.compile(r"^Unwatch "))
                    expect(watch.locator(".icon.glasses")).to_be_visible()
                    watch.click()
                    expect(page.locator("#watch-status")).to_contain_text(
                        "Stopped watching process-smoke.service"
                    )
                    expect(watch).to_have_attribute("aria-pressed", "false")
                    page.get_by_label("Find a process").fill("no-such-process-nonce")
                    expect(page.locator("#process-total")).to_contain_text(
                        "0 processes"
                    )
                    page.get_by_role("link", name="Settings", exact=True).click()
                    expect(page.get_by_label("Live sample interval")).to_have_value("1")
                    services = page.get_by_label("Watched systemd services")
                    expect(services).to_have_value("")
                    services.fill(service)
                    page.get_by_label("Show GPU load").check()
                    page.get_by_label("Show graphics memory").check()
                    page.get_by_label("Monitor min/max range").select_option("24h")
                    page.get_by_role("button", name="Save settings").click()
                    expect(page.locator("#settings-status")).to_contain_text(
                        "Settings saved"
                    )
                    page.get_by_role("link", name="Monitor", exact=True).click()
                    expect(page.locator('.metric[data-metric="gpu"]')).to_be_visible()
                    expect(page.locator('.metric[data-metric="gram"]')).to_be_visible()
                    page.get_by_role("link", name="Processes", exact=True).click()
                    page.get_by_label("Find a process").fill("")
                    expect(watch).to_have_attribute("aria-pressed", "true")
                    watch.click()
                    expect(watch).to_have_attribute("aria-pressed", "false")
                    page.get_by_role("link", name="Settings", exact=True).click()
                    expect(services).to_have_value("")
                    page.get_by_role("link", name="Alerts", exact=True).click()
                    expect(
                        page.get_by_role("heading", name="Alert rules")
                    ).to_be_visible()
                    expect(page.locator("#alert-rules .rule")).to_have_count(8)
                    cpu_threshold = page.locator('[name="cpu-Threshold"]')
                    memory_threshold = page.locator('[name="ram-Threshold"]')
                    expect(
                        cpu_threshold.locator("..").locator(".rule-unit")
                    ).to_have_text("%")
                    expect(
                        page.locator('[name="temperature-Threshold"]')
                        .locator("..")
                        .locator(".rule-unit")
                    ).to_have_text("°C")
                    cpu_threshold.fill("81")
                    memory_threshold.fill("83")
                    page.get_by_role(
                        "button", name="Reset CPU to default", exact=True
                    ).click()
                    expect(cpu_threshold).to_have_value("90")
                    expect(memory_threshold).to_have_value("83")
                    page.get_by_role("button", name="Save rules").click()
                    expect(page.locator("#alerts-status")).to_have_text(
                        "Alert rules saved."
                    )
                core_fixture_route = (
                    "**/api/history?range=1h&cores=1&services=1&performance=1"
                )
                if args.history and args.native_bin:

                    def core_fixture(route):
                        response = route.fetch()
                        if not response.ok:
                            route.fulfill(response=response)
                            return
                        data = response.json()
                        data["cores"] = [
                            row for row in data["cores"] if row[0] == now - 300
                        ]
                        data["services"] = {
                            "archive.service": [
                                [now - 300, 31.1, 4194304, 12.5, 524288]
                            ]
                        }
                        route.fulfill(response=response, json=data)

                    page.route(core_fixture_route, core_fixture)
                page.get_by_role("link", name="History", exact=True).click()
                if args.history:
                    expect(
                        page.get_by_role(
                            "img", name="CPU history over 1 hour", exact=True
                        )
                    ).to_be_visible()
                    expect(page.locator(".history-footer")).to_be_in_viewport(ratio=1)
                    cpu_history = page.locator(".history-card[data-metric=cpu]")
                    expect(cpu_history.locator("h3 .icon.cpu")).to_be_visible()
                    expect(cpu_history).to_contain_text("Min 20.0%")
                    expect(cpu_history.locator("canvas")).to_have_attribute(
                        "data-test-axis-max", "80.0%"
                    )
                    if args.native_bin:
                        performance = page.locator("#performance-history")
                        clock = performance.get_by_role(
                            "img", name=re.compile(r"^(ARM|CPU) clock over 1 hour$")
                        )
                        temperature = performance.get_by_role(
                            "img", name="CPU temperature over 1 hour"
                        )
                        expect(clock).to_be_visible()
                        expect(temperature).to_be_visible()
                        assert (
                            clock.bounding_box()["x"] < temperature.bounding_box()["x"]
                        )
                        assert (
                            clock.bounding_box()["y"] == temperature.bounding_box()["y"]
                        )
                        expect(
                            performance.locator("#performance-legend")
                        ).to_contain_text("Throttling active")
                        performance.get_by_text("Observed throttling intervals").click()
                        expect(
                            performance.locator("#performance-event-list li")
                        ).to_have_count(1)
                        section = page.locator(
                            "#service-history-charts .service-history-card"
                        )
                        expect(
                            section.get_by_role("heading", name="archive.service")
                        ).to_be_visible()
                        expect(
                            section.get_by_role(
                                "img", name="archive.service CPU history over 1 hour"
                            )
                        ).to_be_visible()
                        expect(
                            section.get_by_role(
                                "img",
                                name="archive.service Graphics memory history over 1 hour",
                            )
                        ).to_be_visible()
                        recorded_cores = page.locator(
                            ".history-card[data-metric=cores] .core-chart"
                        )
                        expect(recorded_cores).to_have_count(4)
                        expect(
                            recorded_cores.first.locator("canvas")
                        ).to_have_attribute("data-test-axis-max", "8.0%")
                        expect(recorded_cores.last.locator("canvas")).to_have_attribute(
                            "data-test-axis-max", "100.0%"
                        )
                        page.unroute(core_fixture_route)
                    cpu_history.locator("canvas").press("ArrowRight")
                    expect(cpu_history.locator(".chart-readout")).to_contain_text(
                        "CPU ·"
                    )
                    point = cpu_history.locator("canvas").evaluate("""
                        canvas => {
                          const ctx = canvas.getContext('2d');
                          const pixels = ctx.getImageData(0, 0, canvas.width, canvas.height).data;
                          for (let i = 0; i < pixels.length; i += 4) {
                            if (pixels[i] === 24 && pixels[i+1] === 91 && pixels[i+2] === 177) {
                              return {x: (i/4 % canvas.width) * canvas.clientWidth / canvas.width,
                                      y: Math.floor(i/4 / canvas.width) * canvas.clientHeight / canvas.height};
                            }
                          }
                        }
                    """)
                    assert point
                    cpu_history.locator("canvas").press("Escape")
                    expect(cpu_history.locator(".chart-readout")).to_be_hidden()
                    cpu_history.locator("canvas").hover(position=point)
                    expect(cpu_history.locator(".chart-readout")).to_be_visible()
                    expect(
                        page.get_by_role(
                            "img", name="Memory history over 1 hour", exact=True
                        )
                    ).to_be_visible()
                    for period, label in (
                        ("24h", "24 hours"),
                        ("7d", "7 days"),
                        ("30d", "30 days"),
                    ):
                        page.locator("#history-range").select_option(period)
                        expect(
                            page.get_by_role("img", name=f"Memory history over {label}")
                        ).to_be_visible()
                    with page.expect_response(
                        lambda response: (
                            "/api/history?" in response.url
                            and (response.ok or response.status == 304)
                        ),
                        timeout=11_000,
                    ):
                        pass
                    assert cpu_history.locator("canvas").evaluate(
                        "(c) => c.getContext('2d').getImageData(0,0,c.width,c.height)"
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
                    expect(cpu_history).to_contain_text("No recorded values")
                    expect(cpu_history.locator("canvas")).to_be_hidden()
                    page.unroute("**/api/history?*")
                    page.get_by_role("button", name="Refresh").click()
                    expect(
                        page.get_by_role("img", name="Memory history over 30 days")
                    ).to_be_visible()
                else:
                    expect(page.locator("#history-status")).to_contain_text(
                        "SQLite recording is off"
                    )
                    expect(page.locator("#history-controls")).to_be_hidden()
                page.set_viewport_size({"width": 360, "height": 800})
                overflow_check = """
                    () => [...document.querySelectorAll('body *')].filter(e => {
                      const r = e.getBoundingClientRect();
                      return r.width && r.right > innerWidth + 1;
                    }).map(e => [e.id || e.className || e.tagName, e.getBoundingClientRect().right])
                """
                assert page.evaluate(
                    "document.documentElement.scrollWidth <= innerWidth"
                ), page.evaluate(overflow_check)
                page.get_by_role("button", name="Dark mode").click()
                expect(page.locator("html")).to_have_attribute("data-theme", "dark")
                if args.history:
                    expect(
                        page.get_by_role("img", name="Memory history over 30 days")
                    ).to_be_visible()
                    charts = page.locator(".history-scroll")
                    footer = page.locator(".history-footer")
                    expect(footer).to_be_in_viewport(ratio=1)
                    original_footer_y = footer.bounding_box()["y"]
                    charts.evaluate("(element) => { element.scrollTop = 500; }")
                    assert charts.evaluate("(element) => element.scrollTop") > 0
                    expect(footer).to_be_in_viewport(ratio=1)
                    assert footer.bounding_box()["y"] == original_footer_y
                    assert page.evaluate("document.scrollingElement.scrollTop") == 0
                    expect(page.locator("#history-range")).to_be_in_viewport()
                page.get_by_role("button", name="Open navigation").click()
                page.get_by_role("link", name="Monitor", exact=True).click()
                expect(page.locator("#module")).to_have_text("Monitor")
                if core_cards.count() > 1:
                    boxes = [core_cards.nth(i).bounding_box() for i in range(2)]
                    assert (
                        boxes[0]["x"] < boxes[1]["x"] and boxes[0]["y"] == boxes[1]["y"]
                    )
                assert page.evaluate(
                    "document.documentElement.scrollWidth <= innerWidth"
                ), page.evaluate(overflow_check)
                if args.screenshots:
                    page.screenshot(
                        path=args.screenshots / "dashboard-mobile-dark.png",
                        full_page=True,
                    )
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

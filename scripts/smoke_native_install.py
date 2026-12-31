"""Check an installed native console command outside the source checkout."""

import argparse
import json
import os
import socket
import subprocess
import tempfile
import time
from http.cookiejar import CookieJar
from pathlib import Path
from urllib.error import URLError
from urllib.request import HTTPCookieProcessor, Request, build_opener


def smoke(executable):
    with tempfile.TemporaryDirectory(prefix="pitakt-pip-") as scratch:
        config_home = Path(scratch) / "config"
        data = config_home / "pitakt-native"
        env = os.environ | {"XDG_CONFIG_HOME": str(config_home)}
        args = [executable, "init"]
        setup = subprocess.run(
            args, cwd=scratch, env=env, capture_output=True, text=True, check=True
        )
        generated = setup.stdout.partition("Password: ")[2].splitlines()[0]
        assert len(generated) >= 20
        auth = data / "credentials.toml"
        original = auth.read_bytes()
        assert generated.encode() not in original
        assert auth.stat().st_mode & 0o077 == 0
        second = subprocess.run(
            args, cwd=scratch, env=env, capture_output=True, text=True
        )
        assert (
            second.returncode != 0
            and not second.stdout
            and auth.read_bytes() == original
        )
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        config = data / "config.toml"
        config.write_text(
            config.read_text().replace("port = 8765", f"port = {port}", 1)
        )

        child = subprocess.Popen([executable, "serve"], cwd=scratch, env=env)
        base = f"http://127.0.0.1:{port}"
        http = build_opener(HTTPCookieProcessor(CookieJar()))
        try:
            for _ in range(50):
                if child.poll() is not None:
                    raise RuntimeError(
                        "The installed console command exited during startup"
                    )
                try:
                    with http.open(base + "/", timeout=2) as response:
                        assert b"<title>PiTakt" in response.read()
                        break
                except URLError:
                    time.sleep(0.1)
            else:
                raise RuntimeError("The installed PiTakt server did not start")

            for url in ("/assets/app.css", "/assets/app.js"):
                with http.open(base + url, timeout=2) as response:
                    assert response.status == 200 and len(response.read()) > 100

            login = Request(
                base + "/api/login",
                json.dumps({"username": "admin", "password": generated}).encode(),
                {"Content-Type": "application/json", "X-PiTakt": "1"},
            )
            with http.open(login, timeout=5) as response:
                assert response.status == 200
            with http.open(base + "/api/live", timeout=5) as response:
                live = json.load(response)["data"]
                assert live["cores"]
            with http.open(base + "/api/history?performance=1", timeout=5) as response:
                history = json.load(response)
                assert history["enabled"] and history["rows"]
                assert set(history["fields"]) == {
                    "cpu",
                    "temperature",
                    "ram",
                    "swap",
                    "disk",
                    "download",
                    "upload",
                }
                if live["mhz"] is not None:
                    assert history["performance"]["frequency"]
                if live["throttle"] is not None:
                    assert isinstance(history["performance"]["throttle"][-1][1], bool)
            assert (data / "history.sqlite").is_file()
            with http.open(base + "/api/history/extrema", timeout=5) as response:
                extrema = json.load(response)
                assert extrema["range"] == "all" and "ram" in extrema["extrema"]
            with http.open(base + "/api/history/export", timeout=8) as response:
                archive = json.load(response)
                assert "attachment" in response.headers["Content-Disposition"]
                assert archive["schema_version"] == 1 and archive["system"]
            clear = Request(
                base + "/api/history/clear",
                b'{"confirm":"delete-all"}',
                {"Content-Type": "application/json", "X-PiTakt": "1"},
            )
            with http.open(clear, timeout=5) as response:
                assert json.load(response)["ok"]
            status = Path(f"/proc/{child.pid}/status")
            executable_path = status.with_name("exe").resolve()
            assert (
                executable_path.name == "pitakt"
                and executable_path.parent.name == "pitakt_native"
            )
            memory = {}
            for line in status.read_text().splitlines():
                key, _, value = line.partition(":")
                if key in {"VmHWM", "VmSwap"}:
                    memory[key] = int(value.split()[0])
            assert memory["VmHWM"] <= 20 * 1024 and memory["VmSwap"] == 0, memory
        finally:
            child.terminate()
            assert child.wait(timeout=10) == 0
    print(
        "Installed wheel passed setup, login, assets, live API and clean shutdown: "
        f"{memory['VmHWM'] / 1024:.2f} MiB peak RSS, {memory['VmSwap']} KiB process swap."
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--command", default="pitakt-native")
    smoke(parser.parse_args().command)


if __name__ == "__main__":
    main()

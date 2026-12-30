# Compiled PiTakt prototype

This is a parallel backend for evaluating the Raspberry Pi memory budget.
It serves the existing files under `pitakt/static/` and uses the same
dashboard API paths. It binds to loopback. Keep the existing deployment and
its data directory separate during evaluation.

## Install a local preview wheel

Use the wheel for your Linux architecture. Raspberry Pi OS 64-bit uses the
`linux_aarch64` wheel. A Python virtual environment and pip are sufficient on
the target system. Go is needed only to build the wheel.

```sh
python3 -m venv .venv
. .venv/bin/activate
python -m pip install ./pitakt_native-0.3.0.dev0-py3-none-linux_aarch64.whl
pitakt-native init
pitakt-native serve
```

Save the generated 24-character password shown by `init`. Sign in as
`admin` at [127.0.0.1:8765](http://127.0.0.1:8765). For a headless Pi, use the
SSH tunnel described in the [main README](../README.md). PiTakt stores only
the password hash and keeps the selected password out of its data files.
The dashboard still requires at least 12 characters for a replacement password.
The default data directory is `~/.config/pitakt-native` on Linux, or
`$XDG_CONFIG_HOME/pitakt-native` if set. Existing credentials stay in place
if you run `init` again. History and ntfy are off after setup.

These are local preview wheels. Publication and the release soak test are
still pending.

## Build and test

From this directory, using Go 1.24 or newer:

```sh
go test ./...
go vet ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ../.native-build/pitakt-linux-amd64 .
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o ../.native-build/pitakt-linux-arm64 .
```

To package the ARM64 binary from the project root:

```sh
python scripts/build_native_wheel.py --arch arm64 --binary .native-build/pitakt-linux-arm64
```

From the project root on Linux, with the Python test dependencies installed:

```sh
python scripts/browser_smoke.py --quick --history --ntfy --native-bin .native-build/pitakt-linux-amd64
python scripts/history_smoke.py --seconds 125 --near-capacity --ntfy-tls \
  --automatic --all-modules --verify-shutdown --repeat-ntfy \
  --native-bin .native-build/pitakt-linux-arm64
```

Run the second command on an ARM64 Pi. It creates a private temporary data
directory, a test account, a local TLS receiver and a generated certificate.
It measures the Linux process RSS high-water mark and samples process swap.
The default acceptance limit is 20 MiB peak RSS and 0 KiB observed swap.
The OpenSSL CLI is used by the test fixture.

The prototype supports local authentication, Linux metrics and rankings,
SQLite recording and range queries, test notifications, and automatic
metric alerts over HTTPS. It reads service state through the systemd system
bus when available. It still uses the platform `vcgencmd` utility for firmware
flags where available. It does not install a system service or migrate
an existing database automatically. A longer soak and
application-level security and dependency reviews are still required.

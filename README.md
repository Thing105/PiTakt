# PiTakt

PiTakt is a lightweight monitoring dashboard for Raspberry Pi and other Linux
systems. It shows live CPU, temperatures, memory, storage, network interfaces,
processes and systemd services. SQLite history and ntfy alerts are optional.

## Quick install

Use a regular Linux account on ARM64 or AMD64 with Python 3.11+, venv, pip and
a systemd user session. From the project checkout, build with Go 1.24+ and install:

```sh
bash scripts/install.sh
```

With a prebuilt wheel, use `bash scripts/install.sh --wheel /path/to/your.whl`.
The installer uses pip, enables autostart, and prints the address and the
initial password. For phone access, add `--lan-host` and optionally
`--lan-name`. Follow the [installation and certificate guide](docs/installation.md)
for HTTPS, iPhone and Android.

## Hardware and development

Live CPU graphs follow the logical processors visible to Linux. SQLite can
record up to 128 per-core series. Platform-specific sensors and systemd
information depend on the host. Optional GPU and graphics memory panels
use compatible Linux DRM counters. See the [measured workloads](docs/performance.md)
for Pi and WSL results.

See [history](docs/history.md), [ntfy alerts](docs/ntfy.md), the
[native backend guide](native/README.md), [architecture](docs/architecture.md),
and [security](SECURITY.md). The Python backend remains available for source
development and compatibility tests. Preview wheels are built from source.

PiTakt uses the [MIT license](LICENSE). Wheels carry the notices for their
bundled Go dependencies. The Python backend also uses Waitress and tomli-w.

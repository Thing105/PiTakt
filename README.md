# PiTakt

PiTakt is a lightweight, single-host monitoring dashboard for Raspberry Pi and
other Linux systems. Version 0.1 is in development. It provides live CPU, memory,
storage and network metrics, process rankings and local password authentication.

## Install from source

Use a regular Linux account with Python 3.11 or newer and the Python venv
module installed. From the project directory:

```sh
python3 -m venv .venv
.venv/bin/python -m pip install .
.venv/bin/pitakt init --username admin
.venv/bin/pitakt serve
```

Open [the local dashboard](http://127.0.0.1:8765). PiTakt binds to loopback by
default. For a remote machine, use an SSH tunnel or an HTTPS reverse proxy.

```sh
ssh -N -L 8765:127.0.0.1:8765 user@linux-host
```

Configuration and the password hash live under `~/.config/pitakt/` by default.
Pass `--data-dir /absolute/path` before the command to use another directory.
Edit `config.toml` and restart to apply changes. See
[`config.example.toml`](config.example.toml) for active settings. Store the data
directory privately and exclude it from version control.

For HTTPS, configure the proxy to forward the origin root to the loopback
listener and set `secure_cookie = true`. The app serves HTTP directly, so
enable this setting only when accessing it over HTTPS. Keep the upstream
listener on loopback. Account settings in the dashboard support changing the
password. Changing the password or restarting PiTakt ends current sessions.

Process CPU percentages use one logical CPU as 100%. Rates need two samples.
Hardware reporting depends on the platform and permissions. History,
notifications and systemd installation are tracked in the [roadmap](ROADMAP.md).

## Development

See [architecture](docs/architecture.md), [contributing](CONTRIBUTING.md) and
[security](SECURITY.md). See the [development measurements](docs/performance.md)
for the initial WSL results.

PiTakt uses the [MIT license](LICENSE). Runtime dependencies use their own
licenses: psutil (BSD-3-Clause), Bottle (MIT), Waitress (ZPL-2.1) and tomli-w (MIT).

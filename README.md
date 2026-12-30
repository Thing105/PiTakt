# PiTakt

PiTakt is a lightweight, single-host monitoring dashboard for Raspberry Pi and
other Linux systems. The current development branch provides live CPU, memory,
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
Hardware reporting depends on the platform and permissions.

## Optional history (0.2 development)

Set `enabled = true` in the `[history]` section of `config.toml` and restart
PiTakt. The example configuration shows the full section. The default is off.
`interval` controls how often a point is selected from the live samples (60
seconds by default). Keep it at least as large as the live interval. `days`
defaults to seven days. The selectable fields are `cpu`, `temperature`, `ram`,
`swap`, `disk`, `download` and `upload`. Network rates use bytes per second.

The recorder stores the first point and batches later writes. A normal stop
flushes pending samples. An unexpected shutdown may lose the current batch.
With recording disabled, PiTakt leaves
existing history on disk and does not open it. Retention and the SQLite size
limit can remove old points. See the [history documentation](docs/history.md)
for the authenticated API and storage behavior.

Open **History** in the dashboard and select a metric and time range. The
dashboard loads history when you open the section, change the range or select
**Refresh**. The line leaves gaps where no measurements were available.
A range longer than the configured retention shows only the retained period.

The 0.3 development branch adds optional [ntfy test notifications and automatic
alerts](docs/ntfy.md). Process summaries, systemd alerts and native service
installation are tracked in the [roadmap](ROADMAP.md).

## Development

The [compiled backend prototype](native/README.md) serves the same dashboard.
It is available as a local preview wheel for Linux ARM64 and AMD64. The Python
installation remains the documented deployment path.

See [architecture](docs/architecture.md), [contributing](CONTRIBUTING.md) and
[security](SECURITY.md). See the [development measurements](docs/performance.md)
for the initial WSL results.

PiTakt uses the [MIT license](LICENSE). Runtime dependencies use their own
licenses: Waitress (ZPL-2.1) and tomli-w (MIT).

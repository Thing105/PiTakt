# PiTakt

PiTakt is a lightweight monitoring dashboard for Raspberry Pi and other Linux
systems, developed as an alternative to Glances and RPi-Monitor with local
history and configurable alerts. It shows live CPU, temperatures, memory,
storage, network interfaces, processes and systemd services. It records
history in SQLite and sends alerts and recoveries through ntfy or a custom
HTTP API.

<p align="center">
  <a href="docs/images/monitor-desktop-dark.png"><img src="docs/images/monitor-desktop-dark.png" width="69%" alt="PiTakt on desktop in dark mode with history charts, CPU cores and service status"></a>
  <a href="docs/images/monitor-mobile.png"><img src="docs/images/monitor-mobile.png" width="29%" alt="PiTakt on a phone in light mode with CPU history, temperature and memory"></a>
</p>

The screenshots show a demo system with simulated readings.

## Quick install

On 64-bit Raspberry Pi OS or another ARM64 or x86-64 Linux system, open a
terminal with `curl` and a systemd user session. Run as the account that will
run PiTakt:

```sh
curl -fsSLo pitakt-install.sh https://github.com/Thing105/PiTakt/releases/latest/download/install.sh && bash pitakt-install.sh --release
```

The installer selects and verifies the release wheel, installs it with pip
in a private environment, and offers to install missing system packages on
APT-based systems. Setup asks which LAN address, hostname, username and
password to use. It enables autostart and prints the address and HTTPS
setup steps.

To update, run the same command with `--update` after `--release`. Your
account, configuration, certificates and history stay in your profile.
See the [installation guide](docs/installation.md) for source builds,
offline installation and trusting HTTPS on iPhone or Android.

## Measured resource use

Measured on a **Raspberry Pi 4 Model B with 1 GiB RAM**, running
ARM64 Debian 13.

| Workload | CPU (one core) | Peak process RSS | Process swap |
| --- | ---: | ---: | ---: |
| 120 seconds, no dashboard client | 0.53% | 14.70 MiB | 0 KiB |
| Five minutes, concurrent HTTPS, charts, JSON exports and synthetic alerts | 54.66% | 19.32 MiB | 0 KiB |

Standby used five-second sampling, one-minute SQLite recording and seven
watched services. The combined workload used one-second sampling,
five-second recording and 16 watched services. See the
[benchmark methods and results](docs/performance.md).

## Hardware and development

Live CPU graphs follow the logical processors visible to Linux. SQLite can
record up to 128 per-core series. Platform-specific sensors and systemd
information depend on the host. Optional GPU and graphics memory panels
use compatible Linux DRM counters. See the [measured workloads](docs/performance.md)
for Pi and WSL results.

See [history](docs/history.md), [ntfy alerts](docs/ntfy.md), the
[native backend guide](native/README.md), [architecture](docs/architecture.md),
and [security](SECURITY.md). The Python backend remains available for source
development and compatibility tests.

PiTakt uses the [MIT license](LICENSE). Wheels carry the notices for their
bundled Go dependencies. The Python backend also uses Waitress and tomli-w.

## AI-assisted development

PiTakt is an independently maintained open-source project developed with the
assistance of AI coding tools. Project direction, feature requirements,
testing and release decisions are managed by its maintainer.

# Native PiTakt backend

This is the Go backend built for the Raspberry Pi memory budget. It serves
the dashboard under `pitakt/static/` and binds to loopback by default.
See the [installation guide](../docs/installation.md) for the pip installer,
systemd autostart and phone certificate setup.

## Install a local preview wheel

Use the wheel for your Linux architecture. Raspberry Pi OS 64-bit uses the
`linux_aarch64` wheel. A Python virtual environment and pip are sufficient on
the target system. Go is needed only to build the wheel.

```sh
python3 -m venv .venv
. .venv/bin/activate
python -m pip install ./pitakt_native-VERSION-py3-none-linux_aarch64.whl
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
if you run `init` again. New profiles record the standard system metrics and
per-core CPU to SQLite once a minute. GPU and graphics memory recording and
ntfy notifications are opt-in.

These are local preview wheels. Publication and the release soak test are
still pending.

## Access from the local network

For a new LAN installation, initialize the directory with its private IPv4
address and optional DNS name to generate the TLS files automatically:

```sh
pitakt-native init --lan-host 192.168.1.20 --lan-name mypi.local
pitakt-native serve
```

HTTPS defaults to port 8766 for this setup. Open the HTTP sign-in page to
view the certificate details, download the public CA and open the HTTPS
address. Verify the SHA-256 fingerprint against the one printed by
initialization before installing the CA on your device. The CA signing key
is used only during setup. An existing TLS installation can point
`lan_ca_cert` at its public DER CA certificate to enable these controls.

On HTTPS, **Keep me signed in** persists the session across PiTakt and
browser restarts. PiTakt sets no server-side expiration and periodically
renews the browser cookie during use. Browser cookie limits still apply.
Signing out revokes the current session. Changing account credentials
revokes all sessions. Only token digests are stored in the data directory.

To access the dashboard over HTTP from the same private IPv4 subnet, add
these top-level settings to `config.toml` and restart PiTakt:

```toml
lan_host = "192.168.1.20"
lan_name = "mypi.local"
```

Set `lan_host` to an address assigned to the Pi. A DHCP reservation keeps
this address stable. The optional `lan_name` must match the name published by
the system's mDNS service. The address and configured name use the same port
as the loopback listener. The LAN listener accepts requests from its own
subnet and requires sign-in for metrics and settings. HTTP sends credentials
and session cookies without transport encryption. Use the existing HTTPS
reverse proxy option or configure TLS directly on the LAN listener.

To enable HTTPS on the LAN port, add the PEM certificate chain and matching
private key to the PiTakt data directory and configure both paths at the top
level of `config.toml`:

```toml
lan_tls_cert = "lan-cert.pem"
lan_tls_key = "lan-key.pem"
lan_tls_port = 8766
```

Absolute paths are also accepted. Keep the key accessible only to the PiTakt
service account. The certificate must cover the address or hostname used by
the browser, and the client must trust its issuer. Restart PiTakt and use
`https://` on the configured TLS port. With `lan_tls_port` set, the regular
LAN port continues to serve HTTP. Omit the TLS port to switch that LAN port
to HTTPS. HTTPS uses a separate Secure session cookie.

## Dashboard controls

The Monitor page offers one shared time range for the charts opened in metric
cards. Live cards use a bounded browser-side series. Recorded cards and the
History page reload automatically while visible. The five default metrics and
per-core CPU readings can be selected independently for recording. The server
can sample once a second. SQLite recording has a five-second minimum and uses
batched writes. Core history starts when the feature is first used.

Processes has a filterable, sortable list of up to 4,096 sampled process names
and IDs. The Monitor page contains a separate Top 5 or Top 10 view. Settings can
track up to 16 systemd services, for example `AdGuardHome.service`. Sampling
and service changes apply immediately. Restart the backend for changes to
recording and retention.

Toggle **Watch** next to a process to change the monitored systemd unit or
edit unit names in **Settings**. While SQLite is enabled, watched units
have their own CPU and memory series in **History**. Process, thread and service
CPU are expressed as percentages of the total CPU capacity. Service memory is the cgroup's current
usage in bytes. If the memory controller is unavailable, PiTakt sums readable
process resident memory instead. Shared pages may then be counted in more
than one process. Service accounting requires systemd and cgroup v2.
Use `user:pitakt-native.service` in Settings for a unit in the same user's
systemd manager. User and system units have independent settings and
history, even when their unit names match.

The optional **GPU** and **Graphics memory** cards read Linux DRM sensors
where available. The current system-wide counters use DRM device attributes
such as AMDGPU's `gpu_busy_percent` and `mem_info_vram_used`. When GPU recording
is selected, services can include GPU activity and graphics memory from
per-process DRM counters if the driver and account expose them. GPUs without
these counters and services inaccessible to PiTakt report unavailable values.

The Alerts page configures the delivery server, topic, access token, priority,
retries and alert rules. Changes apply while PiTakt is running. Web connection
settings are saved in the private `ntfy-settings.json` file and take precedence
over the original ntfy connection in `config.toml` and `credentials.toml`.
The dashboard only reports whether a token is saved.
Use **Test enabled alerts** to publish one marked test message for each saved,
enabled rule in order, even while automatic alerts are paused. Each test
uses the regular alert message and the latest sampled value, with a
three-second interval between submissions. The summary counts messages
accepted by ntfy. This test leaves live alert state intact.

System details checks the local APT package indexes at startup and once per
hour. It counts installed, non-held packages with a newer version in the cache.
APT preferences, package dependencies and phased rollout can affect which of
these packages APT would upgrade. PiTakt uses the local indexes as they exist.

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
It measures the Linux process RSS high-water mark, CPU time and observed
process swap. One fully busy logical CPU is 100%.
The default acceptance limit is 20 MiB peak RSS and 0 KiB observed swap.
The OpenSSL CLI is used by the test fixture.

CPU core counts follow the logical processors visible to Linux. History
can record up to 128 core series per sample. Firmware flags use the
platform's `vcgencmd` where available. PiTakt reads service state through the
systemd system bus. On WSL, it sees the Linux virtual machine's metrics.
WSL's DirectX GPU bridge does not supply the DRM counters used by these
optional panels.

The installer configures a systemd user service and preserves an existing
native profile. A fresh install test followed by a longer soak and the
release security and dependency reviews remain open.

# Install PiTakt

PiTakt runs on 64-bit ARM Linux and x86-64 Linux. The installer
uses Python 3.11 or newer, the venv module, pip and a running systemd user
manager. On Debian and Raspberry Pi OS, the usual prerequisite packages
are `python3` and `python3-venv`. Run the installer as the account that will
run PiTakt.

## Install from a GitHub Release

From a terminal, download and run the installer as your regular user:

```sh
curl -fsSLo pitakt-install.sh https://github.com/Thing105/PiTakt/releases/latest/download/install.sh && bash pitakt-install.sh --release
```

The installer picks the matching Linux wheel and verifies its SHA-256
checksum. Released wheels use pip in a private environment and need no
Go toolchain. On APT-based systems, interactive setup offers to install
missing Python, venv or IP tools with sudo. For unattended installs
or other distributions, install the prerequisites using your package
manager first. Install `curl` and `coreutils` before using this command.
To pin a published version, fetch `install.sh` from that release's assets
and use `--release-tag vX.Y.Z`.

## Install from a checkout

The source build also needs Go 1.24 or newer. From an authorized checkout:

```sh
bash scripts/install.sh
```

Build from an exact `vX.Y.Z` Git tag to use that version in the built wheel
and dashboard. Other source checkouts display the development fallback.

This installs PiTakt with pip, starts the user service, and prints the
dashboard address and next steps. On a new profile, the installer proposes
the current private IPv4 address and the hostname published by Avahi when
available. Confirm them, change
them, or enter `local` at the IPv4 prompt to keep PiTakt on loopback.
Use `ip` at the hostname prompt to use the address alone. Choose an account
name and a password of 12–256 bytes, or press Enter to generate a password.
Save a generated password somewhere private. The default local dashboard is
[127.0.0.1:8765](http://127.0.0.1:8765/monitor).

For unattended setup, pass `--non-interactive` and supply the LAN address
and DNS name explicitly if needed. The address example below is a placeholder.

```sh
bash scripts/install.sh --non-interactive --lan-host 192.168.1.20 --lan-name mypi.local
```

The LAN setup page uses HTTP port 8765 and the HTTPS dashboard uses port
8766. The installer prints the addresses for your configuration. Omit
`--lan-name` to use the IPv4 address. A DHCP reservation keeps the configured
address stable. Use `--port` or `--lan-tls-port` to choose other unprivileged ports.

## Install offline with a prebuilt wheel

Download `install.sh`, `SHA256SUMS` and the ARM64 or x86-64 wheel from
[GitHub Releases](https://github.com/Thing105/PiTakt/releases). Check the
wheel and installer against their entries in the checksum file before
running `bash install.sh --wheel ./pitakt_native-*.whl`.

Open [GitHub Actions](https://github.com/Thing105/PiTakt/actions/workflows/ci.yml?query=branch%3Adevelop)
while signed in with repository access. Open the latest successful run on
`develop` and download **pitakt-linux-arm64** for 64-bit Raspberry Pi OS
or **pitakt-linux-amd64** for x86-64 Linux. Each ZIP contains the wheel
and its matching installer and is available for 30 days.

Extract the ZIP on the target machine and run this from the extracted folder:

```sh
bash install.sh --wheel ./pitakt_native-*.whl
```

### Use a separately supplied wheel

Go is only needed on the build machine. Use the wheel for the target
architecture through the same installer:

```sh
bash scripts/install.sh --wheel /path/to/pitakt_native-VERSION-py3-none-linux_aarch64.whl
```

The same flag accepts a trusted HTTPS wheel URL. Pass a local path to
install without a network connection.

For a system without a systemd user manager, install the wheel into a venv
and run PiTakt manually:

```sh
python3 -m venv .venv
.venv/bin/python -m pip install --no-deps /path/to/the-wheel.whl
.venv/bin/pitakt-native init
.venv/bin/pitakt-native serve
```

## Trust HTTPS on your phone

For a new LAN profile, PiTakt creates a local CA and HTTPS certificate. The
installer prints the CA's SHA-256 fingerprint. Open the **LAN setup page**
printed by the installer, expand **View and install the LAN certificate**,
and compare its fingerprint with the one from the installation terminal.
Once they match, download the public CA certificate. Keep the private key
on the server. You can also transfer the public CA file from the Pi over an
already trusted channel.

1. **iPhone or iPad.** Open the certificate and install the downloaded
   profile. In **Settings → General → About → Certificate Trust Settings**,
   enable full trust for the PiTakt CA. [Apple support](https://support.apple.com/en-us/102390)
2. **Android.** Open **Security and privacy → Encryption and credentials →
   Install a certificate → CA certificate** and select the downloaded
   file. The menu names vary by manufacturer. [Google support](https://support.google.com/device-usage-study-help/answer/15713321?co=GENIE.Platform%3DAndroid&hl=en)
3. Open the HTTPS address printed by the installer. Once the browser
   verifies the certificate, sign in. The HTTPS login offers **Keep me
   signed in**. PiTakt renews the browser cookie when you use it, and
   the session has no fixed server-side expiration. Clearing site data
   or signing out requires another login.

Use the same HTTPS address each time so your browser or password manager
recognizes PiTakt. An IP address and a DNS name can be separate password
manager entries. If your manager supports multiple website addresses per
entry, you can add both addresses to your existing PiTakt entry. A DHCP
reservation keeps a bookmarked LAN IP stable.

## Service, updates and removal

The installer enables `pitakt-native.service` for the current user.
If systemd lingering is enabled, the service starts at machine boot before
login. If the installer cannot enable lingering, it reports login-time
autostart. An administrator can enable lingering for the PiTakt account.
On WSL, this applies when the Linux distribution starts.

```sh
systemctl --user status pitakt-native.service
journalctl --user -u pitakt-native.service
```

The default profile is `~/.config/pitakt-native` and the installer puts its
venv in `~/.local/share/pitakt-native/install`. XDG configuration and data
paths override these defaults. The profile contains account settings,
certificates, SQLite history and ntfy settings. Back it up privately before
reinstalling.

Update an installer-managed service with the following command:

```sh
curl -fsSLo pitakt-install.sh https://github.com/Thing105/PiTakt/releases/latest/download/install.sh && bash pitakt-install.sh --release --update
```

The installer downloads the wheel before stopping PiTakt, reuses the
existing profile and restarts the previous installation if the new
dashboard fails its startup check. For offline updates, use
`bash install.sh --update --wheel /path/to/the-new-wheel.whl`.

To remove the default installation, stop and disable the user service
and remove its installer-generated unit file. Confirm these paths if you
have overridden the XDG directories or installed a different instance:

```sh
systemctl --user disable --now pitakt-native.service
rm -- "${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/pitakt-native.service"
systemctl --user daemon-reload
rm -r -- "${XDG_DATA_HOME:-$HOME/.local/share}/pitakt-native/install"
```

To start over with a fresh account, HTTPS certificate and SQLite
database, also remove the profile directory
`${XDG_CONFIG_HOME:-$HOME/.config}/pitakt-native` after any desired backup.

For a parallel test install, choose a separate `--instance` and free ports.
The installer names the service and profile after that instance.

After signing in, use **Settings** for optional SQLite history and **Alerts**
for [ntfy](ntfy.md).

## Export or delete recorded history

**History → CPU performance** shows CPU clock and recorded CPU
temperature on the same timeline. Shaded bands indicate observed
throttling, and dashed lines mark the observed start and stop. Clock
speed uses the SQLite recording interval. Firmware status is sampled, so
shorter events between observations may be missed.

Use **History → Export JSON** to download the complete database of
measurements, including previously watched services. The JSON contains separate
`system`, `cores`, `cpu_frequency`, `throttling_events` and `services` tables.
Timestamps are Unix seconds in UTC,
and units are described in the export metadata. To analyze it in Excel,
import it using Power Query and expand the table you want. Group service
measurements by `unit`; the system table has one column per metric. Core
readings are ordered by zero-based CPU index.

Use **Settings → Monitor min/max range** to choose which recorded values
appear under live measurements. Use **Delete all history** to empty every
recording, including buffered points. New samples are recorded according
to the current settings.

If a new installation uses the same address, trust its new CA and sign in
again. An HTTPS response with status 403 and a subnet message means the
phone is reaching PiTakt from outside its configured IPv4 subnet.

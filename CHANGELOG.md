# Changelog

## Unreleased

- Prepare GitHub Release wheels for ARM64 and AMD64, and support verified downloads and profile-preserving updates in the installer.
- Make the whole CPU and CPU cores cards clickable, give the desktop core meters more room, and use slim scrollbars with transparent tracks.
- Reduce ARM64 standby CPU use by limiting Go scheduler overhead and collecting process details, interface addresses and package updates on dashboard demand.
- Queue automatic alerts before history writes and retry admission when a destination's queue is full.
- Reuse unchanged History snapshots and notification connections, and reduce allocation churn in SQLite export and service charts.
- Add ntfy app store links with offline QR codes and an independent custom JSON API destination for alerts.
- Keep the latest recording status visible in the History footer while the charts scroll.
- Compare CPU clock and temperature on a shared history timeline with observed throttling intervals.
- Show free, used and total storage, zero upload and download rates, and configured alarm thresholds on the Monitor.
- Keep process table headings and pagination visible while scrolling, and show service watch state with an offline glasses icon.
- Accept the configured LAN host when a client omits the port and include the canonical address in HTTP 421 responses.
- Use the hostname Avahi actually publishes as the interactive LAN setup suggestion.
- Guide fresh installations through LAN and account setup.
- Scope remembered sign-ins to the installation and allow account name changes.
- Add recorded min/max ranges, complete JSON export and confirmed history deletion.
- Keep history controls visible while scrolling, stabilize process columns and prioritize unhealthy watched services.
- Show the release tag in the dashboard when building from a version tag.
- Build and test downloadable Linux ARM64 and AMD64 installer bundles in GitHub Actions.
- Resolve a watched process to its own systemd user unit when available.
- Show process, thread and watched-service CPU as a share of total CPU capacity in live views and history.
- Toggle service monitoring from the process list and keep the state in sync with Settings.
- Record watched systemd service resources and add optional GPU and graphics memory charts.
- Enable SQLite by default for standard system metrics and CPU cores on new native profiles.
- Install PiTakt from source or a pip wheel and enable a systemd user service.
- Report the local and LAN addresses and the certificate fingerprint at setup.
- Record up to 128 logical CPU core series and query chart buckets in grouped SQLite reads.
- Send a clearly marked ntfy test notification for each enabled alert rule.
- Support HTTPS on the native LAN listener with a user-supplied certificate.
- Generate a local certificate during LAN setup, and show its fingerprint and download on the sign-in page.
- Support password manager detection at sign-in and renew persistent HTTPS sign-ins without a fixed server-side expiration.
- Draw a separate chart per CPU core and scale the vertical axes to the displayed values.
- Show alert threshold units and reset individual rules to their defaults.
- Allow direct dashboard access from the same private IPv4 subnet when a LAN address is configured.
- Show newer installed-package versions from the local APT indexes in System details.
- Configure the ntfy connection, access token and active alert rules from the dashboard.
- Add an optional ntfy connection check with a test notification from the dashboard.
- Add opt-in threshold alerts with cooldown, hysteresis and recovery messages.

- Add opt-in SQLite recording, per-metric selection, retention and a bounded
  authenticated history API.
- Add responsive dashboard charts for one hour, 24 hours, seven days and
  30 days where data is available.

## 0.1.0 (unreleased)

- Add live system and process metrics, an offline dashboard and local sign-in.
- Provide a native Python installation path and Linux CI checks.

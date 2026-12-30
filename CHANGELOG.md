# Changelog

## Unreleased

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

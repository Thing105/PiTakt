# Roadmap

| Version | Scope | Exit criteria |
| --- | --- | --- |
| 0.1 | Live Linux metrics, top CPU and RAM processes, responsive dashboard, authentication | Validated metrics, authenticated local install, desktop and mobile smoke tests |
| 0.2 | Optional SQLite recording, retention and graphs | Independent metric switches, bounded storage and recording-off tests |
| 0.3 | ntfy rules and test notifications | Duration, hysteresis, cooldown, recovery, delivery failure and privacy checks |
| 0.4 | systemd status, threads, native installer and profiling | Verified installs, service transitions and Raspberry Pi measurements |
| 1.0 | Release preparation | Pi ARM64 and Linux AMD64 validation, security review, operating docs and owner approval |

## 0.1 implementation plan

1. Verify sampler output on Linux. Check CPU deltas, process churn and unavailable sensors. Reports identify unsupported measurements.
2. Connect an authenticated WSGI endpoint to one shared snapshot. Default to loopback. Check login, session expiry, rate limits, CSRF, password changes and startup with missing credentials.
3. Build the offline dashboard. Verify CPU, per-core activity, temperature, memory, swap, storage, network and process rankings. Check light and dark modes and layouts from 360 pixels upwards.
4. Verify native virtual-environment installation and package assets. Measure idle and visible dashboard CPU/RSS. Use CI for regression checks and record hardware limitations.

History, alerts and advanced service integration follow as separate slices.

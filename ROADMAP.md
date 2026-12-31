# Roadmap

| Version | Scope | Exit criteria |
| --- | --- | --- |
| 0.1 | Live Linux metrics, top CPU and RAM processes, responsive dashboard, authentication | Validated metrics, authenticated local install, desktop and mobile smoke tests |
| 0.2 | Optional SQLite recording, retention and graphs | Independent metric switches, bounded storage and recording-off tests |
| 0.3 | Native installer, LAN HTTPS, SQLite charts, watched services and alert delivery | Pi ARM64 resource checks, release wheels, and verified installation and update instructions |
| 0.4 | Broader Linux and Raspberry Pi compatibility | Install, upgrade and monitor on additional Pi models and native AMD64, and document supported GPU sensors |
| 1.0 | Stable installation, upgrades and operation | Confirm the support matrix, review security and verify migrations, recovery and multi-day operation |

The current Raspberry Pi performance gate is at most 20 MiB peak process RSS
and 0 KiB observed process swap. Keep cold install and combined benchmarks
separate from the multi-day soak. See the [measured workloads](docs/performance.md).

## 0.1 implementation plan

1. Verify sampler output on Linux. Check CPU deltas, process churn and unavailable sensors. Reports identify unsupported measurements.
2. Connect an authenticated WSGI endpoint to one shared snapshot. Default to loopback. Check login, session expiry, rate limits, CSRF, password changes and startup with missing credentials.
3. Build the offline dashboard. Verify CPU, per-core activity, temperature, memory, swap, storage, network and process rankings. Check light and dark modes and layouts from 360 pixels upwards.
4. Verify native virtual-environment installation and package assets. Measure idle and visible dashboard CPU/RSS. Use CI for regression checks and record hardware limitations.

History, alerts and advanced service integration follow as separate slices.

## 0.2 implementation slices

1. Connect the optional SQLite recorder and authenticated range queries. Check
   the disabled path, retained samples, batching and database errors. Measure
   the peak RSS and process swap on the Raspberry Pi with recording and polling.
2. Add the history chart with the four time ranges and states for missing or
   disabled data. Verify desktop and mobile layouts against the recorder.
3. Check sustained recording, database size and retention using a longer run.

## 0.3 implementation slices

1. Connect the optional ntfy transport and protected test notification. Verify
   retry limits, the credential path and the Pi memory budget with history on.
2. Connect threshold rules with duration, hysteresis, cooldown and recovery.
   Simulate metrics, outages and skipped samples in automated tests.
3. Add optional process summaries with privacy checks and finish configuration
   documentation and combined resource testing.

## 0.4 compatibility

1. Validate the release installer and profile-preserving updates on additional
   64-bit Raspberry Pi models and a non-WSL AMD64 Linux host.
2. Verify per-core charts and watched-service behavior across more CPU and
   systemd configurations. Check history when optional sensors are unavailable.
3. Document which Linux DRM drivers expose usable GPU and graphics memory
   data. Investigate WSL's GPU bridge separately.

## 1.0 stable operation

1. Publish the tested platform matrix and finish the security review of
   sessions, LAN access, notification secrets and release assets.
2. Verify clean installation, upgrades, failed-update recovery and migration of
   older SQLite profiles across the supported platforms.
3. Repeat multi-day runs and isolated load tests on representative hardware.
   Verify boot-time startup, bounded retention, and alerts and recoveries
   through network interruptions.

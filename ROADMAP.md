# Roadmap

| Version | Scope | Exit criteria |
| --- | --- | --- |
| 0.1 | Live Linux metrics, top CPU and RAM processes, responsive dashboard, authentication | Validated metrics, authenticated local install, desktop and mobile smoke tests |
| 0.2 | Optional SQLite recording, retention and graphs | Independent metric switches, bounded storage and recording-off tests |
| 0.3 | ntfy rules and test notifications | Duration, hysteresis, cooldown, recovery, delivery failure and privacy checks |
| 0.4 | systemd status, threads, native installer and profiling | Verified installs, service transitions and Raspberry Pi measurements |
| 1.0 | Release preparation | Pi ARM64 and Linux AMD64 validation, security review, operating docs and owner approval |

The current Raspberry Pi performance gate is at most 20 MiB peak process RSS
and 0 KiB observed process swap. Keep cold install and combined benchmarks
separate from the multi-day soak. See the [measured workloads](docs/performance.md).

Before the first release, repeat a clean install on the target Pi, then run
the multi-day soak. Expand hardware coverage to more Raspberry Pi models
and a non-WSL AMD64 system with compatible DRM counters. GPU telemetry for
other drivers and the WSL DirectX bridge remains open.

Run the extended Raspberry Pi soak test during preparation for the first
release. Before then, use short isolated install, compatibility and resource
tests so development can continue without changing the existing deployment.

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

# Architecture

Run one unprivileged process per machine. Python 3.11+ provides TOML input, SQLite,
TLS and the standard library primitives for password storage. Use psutil for Linux
metrics, Bottle for routing, Waitress with a small worker pool for HTTP and
tomli-w for atomic configuration updates. No build step, agent on other hosts,
external database, CDN or mandatory remote service.

## Layout and data flow

- `pitakt/metrics.py` samples once per interval and keeps the latest snapshot. Process and thread CPU
  use changes in user + kernel time divided by elapsed time. One busy core is
  100%. The first observation has no rate.
- In 0.2, SQLite will record selected numeric observations in batches. Chart
  queries will aggregate into a bounded number of points.
- In 0.3, the alarm engine will keep rule state per metric or unit. A bounded
  worker queue will separate delivery latency from sampling.
- `pitakt/config.py`, `web.py` and `__main__.py` manage local configuration,
  authenticated requests and lifecycle. Keep secrets outside the web root.
  Bind to loopback by default. Terminate TLS at a local proxy for remote access.
- `pitakt/static/` contains the mobile dashboard. Visible tabs poll a shared
  snapshot. The browser never initiates a system measurement.
- `tests/`, `scripts/`, `deploy/` and `.github/workflows/` support repeatable
  tests, measurement, native installation and CI.

See the [roadmap](../ROADMAP.md) for milestones and acceptance checks.

Target steady-state RSS below 50 MiB on the 1 GiB Pi. Measure idle, visible
dashboard and recording separately. Record the platform and workload with
each result. Do not equate development-host measurements with Pi performance.

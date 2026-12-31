# Architecture

The native Go backend runs as one unprivileged process. Linux procfs and
sysfs supply CPU, system and process data. Route netlink supplies network
information, and the system D-Bus supplies optional systemd service state.
The backend serves the plain HTML, CSS and JavaScript dashboard from
`pitakt/static/`. Visible pages poll a shared snapshot.

## Layout and data flow

- `native/metrics.go` samples once per interval. CPU rates need two samples.
  Process, thread and service CPU use 100% as the full capacity of the host.
  Procfs process
  start times distinguish reused process and thread IDs.
- `native/history.go` batches optional SQLite recordings and bounds query size.
  CPU cores are selected separately from the other metrics.
- `native/notify.go` evaluates threshold rules and queues optional ntfy and
  custom API alerts. Network delivery runs independently of the sampler.
- The HTTP layer defaults to loopback. An optional private IPv4 LAN listener
  can serve HTTPS. Normal sessions live in memory. An opt-in remembered
  HTTPS session stores its opaque token digest in the private profile.
- `scripts/install.sh` builds or installs the pip wheel and enables a systemd
  user service. The Python backend in `pitakt/` remains available for
  compatibility and tests.

See the [roadmap](../ROADMAP.md) and [performance measurements](performance.md).
The Raspberry Pi acceptance target is 20 MiB peak process RSS and zero observed
process swap under the documented combined workload. Measurements identify the
host and workload.

## Decision records

- [Native runtime and installation](decisions/0002-native-runtime-and-installation.md)
- [Local and LAN access](decisions/0003-local-and-lan-access.md)
- [Bounded history and resource use](decisions/0004-bounded-history-and-resource-use.md)
- [Service identity and alert delivery](decisions/0005-service-identity-and-alert-delivery.md)

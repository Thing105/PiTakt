# PiTakt v0.3.0 performance

These measurements cover the native release candidate. CPU use is the
PiTakt process CPU time divided by wall time, expressed as a percentage
of one logical core. Peak RSS is the highest resident memory reported
for the PiTakt process. Process swap is sampled during each run. Test
clients, synthetic alert receivers and the existing PiTakt installation
are outside these process measurements.

## Raspberry Pi 4

Raspberry Pi 4 Model B Rev 1.5 with four ARM64 cores and 1 GiB RAM
(927,316 KiB reported by Linux). The system ran Debian 13 (trixie) with
kernel `6.18.65+rpt-rpi-v8`. The installed PiTakt service stayed online
while the benchmark ran with separate ports and a temporary profile.

### Standby

With no dashboard client, the five-second sampler used **0.53% of one
core** over 120 seconds. Peak sampled RSS was **14.70 MiB** and process
swap stayed at **0 KiB**. With history set to one minute and seven watched
services, SQLite added two system, core and frequency samples and 14
service samples. The database passed its integrity check.

### Combined workload

The benchmark seeds SQLite to 1,996 of its 2,048 allowed 4 KiB pages
(7.80 MiB), with 29 days of synthetic system, per-core, service, GPU and
throttling records, including 16 watched services. The test samples
every second and records every five seconds. Authenticated HTTPS
clients poll live metrics and processes every second, rotate through
chart ranges, request extrema and periodically download a complete
JSON export. Synthetic readings
cross all eight alert thresholds and trigger recoveries. Both
destinations receive messages over local HTTPS.

Over five minutes, PiTakt averaged **54.66% of one core** and reached
**19.32 MiB RSS** with **0 KiB process swap**. It completed 300 live
reads, 300 process reads, 88 chart responses and 10 full exports
(160.1 MiB of JSON). A further 57 chart requests reused the current
result with HTTP 304. SQLite recorded 60 new system samples and
passed its integrity check. Each destination received 152 alerts and
152 recoveries. The custom API received 95% of observed events within
0.196 seconds of the sample.

### Alerts with no dashboard client

In a 70-second run with the same seeded history and synthetic alerts
but no frontend polling, PiTakt averaged **6.44% of one core** and
reached **16.31 MiB RSS** with **0 KiB process swap**. Each local HTTPS
destination (ntfy and the custom API) received 40 alerts and 32
recoveries. The custom API received 95% of observed events within
0.315 seconds of the sample. SQLite recorded 14 new system samples.

### Alert delivery under CPU contention

A 70.86-second run pinned PiTakt, the HTTPS clients and receivers, and
two CPU workers to the same core. PiTakt averaged 33.26% of that core,
and the workers used 65.38%. Each destination received 40 alerts and
40 recoveries. For the custom API, 95% of observed events arrived
within 2.03 seconds of the sample, with a maximum of 2.12 seconds.
PiTakt reached **18.80 MiB RSS** and **0 KiB process swap**. SQLite
recorded 14 system samples and passed its integrity check. Thirteen
history chart requests returned HTTP 503 under this pressure.

## x86-64 on WSL2

The 120-second combined workload ran on Ubuntu 26.04 LTS in WSL2
(kernel `6.18.33.2-microsoft-standard-WSL2`) with an AMD Ryzen 9
7950X3D, 32 logical CPUs and 31.2 GiB of RAM visible to Linux.
PiTakt averaged **17.79% of one core** and reached **21.16 MiB RSS**
with **0 KiB process swap**. It completed 120 live reads, 120 process
reads and four full JSON exports. SQLite passed its integrity check.
Each local HTTPS destination received 64 alerts and 56 recoveries.
The 20 MiB acceptance target is defined for the Raspberry Pi 4.

## Reproduce the combined workload

Use Python 3, OpenSSL and Go 1.24 or newer. Build a benchmark-only
binary from the release source. Pass a private IPv4 address assigned to
the test machine. The runner selects unused ports and generates its
own profile, credentials, database and certificates.

```sh
mkdir -p .native-build/release-performance
python scripts/native_load_benchmark.py build --arch arm64 \
  --output "$PWD/.native-build/release-performance/pitakt-bench-arm64"
python scripts/native_load_benchmark.py run \
  --binary .native-build/release-performance/pitakt-bench-arm64 \
  --assets pitakt/static --lan-ip 192.168.1.20 --seconds 300 \
  --output .native-build/release-performance/pi-combined.json
```

Use `--arch amd64` and the matching binary name for x86-64 Linux. The
benchmark supplies synthetic GPU values and alert transitions. Actual
GPU sensors and delivery over the internet depend on the machine and
network.

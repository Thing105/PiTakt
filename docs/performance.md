# Development measurements

## Standby with SQLite on Raspberry Pi 4

The standby runs used an isolated ARM64 process on the same 1 GiB Raspberry
Pi 4 and Debian 13 system below. Each measured 120 seconds after an
eight-second warm-up with zero authenticated clients, five-second
sampling, 60-second SQLite recording, core history and seven watched
services. CPU percentages refer to one logical core.

| Variant | Mean CPU |
| --- | ---: |
| Reference `4805091` | 5.23% |
| On-demand APT scan | 5.26% |
| On-demand APT scan and dashboard details | 2.20% |
| On-demand APT scan and two Go scheduler slots | 1.15% |
| On-demand APT scan and details with two Go scheduler slots | 0.29% |
| Final build with the same defaults | 0.53% |

Go's background garbage-collection workers accounted for 58% of sampled
CPU time in a separate reference profile covering startup and standby.
The process scan was the costliest part of the sampler and accounted for
9% of sampled CPU time directly. The ARM64 build limits default Go
scheduler parallelism to two slots and honors an explicit
`GOMAXPROCS` setting. An authenticated dashboard poll requests process
details and interface addresses for subsequent sampling ticks. The APT
check starts on demand and caches the result for one hour.

The final standby run reached 15,056 KiB sampled RSS and 0 KiB process
swap. It added two system, core and frequency samples and 14 watched
service samples. SQLite returned `ok` for its integrity check. Core
and service sampling, network-rate counters, throttle observations and
automatic alert checks use the regular sampling schedule.

In a 70-second test with no frontend polling, synthetic transitions
delivered 40 alerts and 32 recoveries to each local HTTPS destination
(ntfy and custom API). SQLite recorded 14 new system samples. A
separate 70-second combined-load run with two scheduler slots reached
19,640 KiB peak RSS and 0 KiB process swap.

## Five-minute full-load benchmark

The test ran on a Raspberry Pi 4 Model B Rev 1.5 with four ARM64 cores,
927,316 KiB of reported RAM, Debian 13 and kernel
`6.18.65+rpt-rpi-v8`. The usual PiTakt service stayed online. Its process
and data directory were separate from the benchmark. The CPU governor was
`ondemand`, the maximum configured frequency was 1,800 MHz and the
hardware reported no real throttling during the system check.

The starting SQLite database occupied 1,996 of 2,048 allowed 4 KiB
pages (7.80 MiB). It contained 6,462 system, core, GPU and frequency
samples, 1,393 throttling observations and 103,392 service samples
across 16 watched units. The fixture covered 29 days and populated
every metric, including GPU and graphics memory.

The native sampler ran every second and SQLite recorded every five
seconds. Authenticated HTTPS clients read live metrics and processes
every second, rotated through all four chart ranges every two
seconds, requested extrema, and downloaded a complete JSON export
every 30 seconds. History queries included cores, services and CPU
performance. The benchmark build executes the real sampler first,
then supplies repeatable readings that alternate through all eight
alarm thresholds. Both ntfy and the custom API delivered alarm and
recovery messages to temporary HTTPS receivers on the Pi. No hardware
was intentionally overheated or undervolted.

CPU is PiTakt's process CPU time divided by measured wall time. On this
four-core Pi, 100% of one core is 25% of total CPU capacity. Peak RAM is
the kernel's `VmHWM`; process swap was sampled every 250 milliseconds.
The benchmark also tracks CPU time for child helpers separately.
External clients, the local test receiver and the existing PiTakt process
are outside these process measurements.

| Run | Duration | Peak RSS | Process swap | Mean CPU, one core | Mean export | Fast history reuses |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Reference `453a762` | 300.04 s | 20,744 KiB | 0 KiB | 161.76% | 12.08 s | 0 |
| Conditional history and streamed JSON row encoding | 300.00 s | 21,052 KiB | 0 KiB | 60.05% | 1.68 s | 57 |
| Compact service charts, bounded TLS connection reuse and 9 MiB ARM64 Go memory target | 300.26 s | 20,300 KiB | 0 KiB | 82.31% | 3.45 s | 48 |

Each run completed 300 live reads, 300 process reads and ten exports,
transferring 151–160 MiB of JSON. SQLite recorded 60 new system samples
per run and passed its integrity check. Neither the live nor the history
client saw unexpected HTTP statuses. Both destinations received 160 alerts
and 152 recoveries in each of the first two runs, and 152 alerts and
152 recoveries in the final run.

The largest improvement came from writing export rows directly into
a bounded buffer instead of sorting and encoding a new map for every
record. A conditional chart request reuses the visible snapshot until
the database revision or time window advances. The first optimization
cut CPU use and export time substantially, but its peak exceeded the
20,480 KiB RAM target. The lower ARM64 memory target added CPU cost
compared with the first optimization. The final implementation met the
RAM and process-swap targets, used 49% less process CPU than the reference
and exported about 71% faster. It took 82.32% of one core when child
helpers are included. The Pi started the final run at 37.0 °C and ended
at 36.5 °C.

### Resource budget from this workload

- **Process memory.** Reserve about 24 MiB per PiTakt process for planning
  under this workload, plus memory for Linux and other services. Actual
  peak process RSS in the final run was 19.82 MiB, 180 KiB below the
  acceptance threshold, with 0 KiB observed process swap.
- **CPU.** Allow roughly one logical core of this Pi 4 during sustained
  concurrent dashboard, archive, export and notification activity. Mean
  PiTakt CPU was about 20.6% of the four-core machine. The first 30-second
  interval averaged 92% of one core.
- **Storage.** Allow at least 32 MiB for SQLite, one large temporary JSON
  export and headroom for database writes, plus the installed package.
  The final run wrote about 206 MiB because it performed ten complete
  exports in five minutes. This write rate describes the stress workload.

To reproduce, build the benchmark-only binary on Linux with Go, then run
it on the target Linux host with Python 3 and OpenSSL. Pass a private
IPv4 address assigned to that host; the script selects unused test ports
and creates its own profile, credentials and certificates.

```sh
mkdir -p .native-build/full-load
python scripts/native_load_benchmark.py build --arch arm64 \
  --output .native-build/full-load/pitakt-bench-arm64
python scripts/native_load_benchmark.py run \
  --binary .native-build/full-load/pitakt-bench-arm64 \
  --assets pitakt/static --lan-ip 192.168.1.20 --seconds 300 \
  --output .native-build/full-load/result.json
```

## Alert CPU cost and delivery under CPU contention

On the same Pi 4, two 48-second runs bound to core 3 used the same
one-second sampler, live API reads and eight oscillating alarm rules.
SQLite and exports were disabled for this comparison. With automatic
delivery paused, PiTakt used 5.27% of one core. With ntfy and the custom
API sending over local HTTPS, it used 8.33%. The measured increment
was **3.06 percentage points of one core**, approximately 0.77% of
the four-core machine. Each destination accepted 24 alerts and 24
recoveries in the active run.

A separate 81.57-second run used the full SQLite and export workload,
with PiTakt, both receivers and two busy workers sharing core 3.
PiTakt used 31.73% of that core and the two workers used 66.95%.
Each destination accepted 48 alerts and 40 recoveries across the
test run, including startup; the workload can end with an active
alert. The custom API received 95% of observed events within
1.88 seconds of the sample, with a maximum of 1.98 seconds. Thirteen
history requests returned HTTP 503 under this pressure. Peak PiTakt
RSS was 19,260 KiB with 0 KiB process swap.

Automatic dispatch now takes place before the current SQLite write.
A queue-full test verifies that the observed alert and corresponding
recovery are retained and enqueued in order. This test exercises
CPU contention with reachable local endpoints.

For the A/B comparison, use the benchmark run command above with
`taskset -c 3`, `--seconds 48 --alerts-only` and add
`--mute-alerts` for the control. For the saturated-core case, run
with `taskset -c 3 --` before the Python command and pass
`--seconds 80 --contenders 2` to the benchmark.

## Native installer preview benchmark

| Platform | Workload | Duration | Peak process RSS | Observed swap | Mean process CPU |
| --- | --- | ---: | ---: | ---: | ---: |
| Raspberry Pi 4, 1 GiB, ARM64 | Live metrics | 25 s | 13.37 MiB | 0 KiB | 0.44% |
| Raspberry Pi 4, 1 GiB, ARM64 | Combined | 70 s | 17.58 MiB | 0 KiB | 14.77% |
| Ubuntu WSL2, AMD64, 32 logical CPUs | Live metrics | 25 s | 12.82 MiB | 0 KiB | 0.92% |
| Ubuntu WSL2, AMD64, 32 logical CPUs | Combined | 70 s | 17.43 MiB | 0 KiB | 7.61% |

CPU is the measured process CPU time divided by wall time, expressed as a
percentage of one logical CPU. Live-only uses five-second sampling and
local API reads. The combined workload samples once a second, records
every five seconds, and polls the live API, processes, per-core charts and
long-range history against a near-capacity SQLite database. It includes
systemd status, automatic alerts and two notifications to a verified local
HTTPS receiver. Both machines recorded every logical CPU exposed to the
test process, four on the Pi and 32 in WSL. These are short isolated
measurements, including the preview's startup RSS but excluding browser
memory and child helper CPU time.

The grouped SQLite queries reduce the number of per-bucket calls. A 10 MiB
Go memory target reduces garbage-collection overhead while leaving the Pi
below the 20 MiB process RSS gate in this workload. The multi-day soak
remains a separate acceptance step.

The same 70-second Pi workload with watched-service history and its queries
enabled measured **17.46 MiB** peak process RSS, **18.08%** of one logical CPU,
and **0 KiB** observed process swap. GPU measurement was disabled in that run.
The dashboard expresses process and service CPU as a share of the whole CPU.

## Earlier Python measurements

These are short smoke measurements of the installed 0.1 development build on
Ubuntu under WSL2, AMD64, Python 3.14.4. PiTakt sampled every five seconds.
Each case used a 15-second window in each of two runs. RSS is the highest observed process RSS.
CPU is process CPU time divided by elapsed time, expressed as a percentage of
one logical CPU.

| Case | Peak RSS | CPU |
| --- | ---: | ---: |
| Idle, zero clients | 28.4–28.5 MiB | 0.00–0.13% |
| One visible Chromium dashboard | 29.3–29.4 MiB | 0.07–0.13% |

The lower idle CPU value was below the resolution of the short run. Chromium ran
outside the measured process. Raspberry Pi measurements, sensor validation
and a longer run remain open. Measure recording after the 0.2 integration.

To repeat, use a Linux virtual environment with PiTakt, Playwright and its
Chromium browser installed, then run `python scripts/browser_smoke.py`.

## 0.2 SQLite recording on Raspberry Pi 4

A 65-second test on a Raspberry Pi 4 with 1 GiB RAM and 64-bit Debian 13
ran a temporary PiTakt instance alongside the existing deployment. It used
five-second live sampling, ten-second history sampling and authenticated
requests to both APIs every five seconds. The five default metrics were
enabled. Process memory was sampled every 250 milliseconds.

| Peak RSS | Peak process swap | Committed samples | SQLite size |
| ---: | ---: | ---: | ---: |
| 28.54 MiB | 0 KiB | 6 | 8 KiB |

This run exercised a new database and one batch. Reproduce it with
`python scripts/history_smoke.py`.

A second test preloaded seven days of synthetic observations at one-minute
intervals. It queried the one-hour and seven-day ranges as well as the live
endpoint every five seconds while collecting new samples. The original SQL
grouping reached 31.34 MiB RSS. After switching to indexed queries for each
bucket, the same workload produced the following result.

| Duration | Peak RSS | Peak process swap | Stored rows | Seven-day points | SQLite size |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 125 s | 28.97 MiB | 0 KiB | 10,089 | 360 | 228 KiB |
| 185 s, chart API | 29.02 MiB | 0 KiB | 10,093 | 360 | 228 KiB |

This short run exercised a full query window with synthetic data. A sustained
deployment with weeks of real observations remains to be measured. Reproduce
the populated test with `python scripts/history_smoke.py --seconds 185 --seed-days 7`.

### Near-capacity database and shutdown

A 125-second run used all seven metrics and a temporary database preloaded
close to its 8 MiB limit. It polled live, one-hour and 30-day data every five
seconds. PiTakt pruned the expired and oldest rows, kept recording new rows
and committed the pending batch after SIGTERM.

| Peak RSS | Peak process swap | Stored rows before shutdown | SQLite size |
| ---: | ---: | ---: | ---: |
| 29.00 MiB | 0 KiB | 55,948 | 7.96 MiB |

Reproduce this test with
`python scripts/history_smoke.py --seconds 125 --near-capacity --verify-shutdown`.

## 0.3 ntfy transport on Raspberry Pi 4

The bench used a nearly full SQLite history, five-second polling and a
temporary ntfy receiver on the Pi. No traffic went to a public ntfy server.
Each run lasted 70 seconds. The HTTPS receiver required a temporary access
token and used a local CA trusted only by the benchmark process.

| Transport or experimental setup | Peak RSS |
| --- | ---: |
| Loopback HTTP without a token | 29.17 MiB |
| HTTPS with a full CA bundle | 31.84 MiB |
| HTTPS with the hashed CA directory | 30.96 MiB |
| Hashed CA directory and one HTTP worker | 30.67 MiB |
| Hashed CA directory and `MALLOC_ARENA_MAX=1` | 30.02 MiB |
| Hashed CA directory with a smaller SQLite read cache and one malloc arena | 30.03 MiB |
| Hashed CA directory with one malloc arena and a 16 KiB trim threshold | 29.98 MiB |
| Same allocator tuning, 125-second repeat | 30.09 MiB |

The first three measurements use RSS sampling. The remaining cases use the Linux
kernel RSS high-water mark to account for brief allocations. The branch keeps
two HTTP workers and does not override the system allocator settings.
The smaller SQLite cache produced no useful memory saving and was reverted.
Authenticated HTTPS delivery worked. The combined history and HTTPS workload
still exceeds 30 MiB with the default allocator settings. The tuned result
was close to the limit and the longer repeat exceeded it. The tuning is not a
reliable way to meet the target and is not applied in PiTakt.

Run `python scripts/history_smoke.py --seconds 70 --near-capacity --ntfy-tls`
to repeat the HTTPS test. The test needs the OpenSSL command-line tool to
create a temporary certificate.

### Automatic delivery

The local HTTPS receiver accepted both an automatic RAM alert and a manual
test notification. The near-capacity history workload with the standard
allocator reached 31.00 MiB in a 70-second run. A 95-second run using one malloc
arena and 16 KiB trim and mmap thresholds reached 30.00 MiB RSS and 0 KiB
process swap. It still failed the strict below-30-MiB check. PiTakt does not
apply those allocator settings.

To repeat with the standard allocator, run
`python scripts/history_smoke.py --seconds 70 --near-capacity --ntfy-tls --automatic`.

## Current acceptance target

The resource test now defaults to at most 20 MiB peak process RSS and 0 KiB
observed process swap. It uses Linux `VmHWM` for RSS and samples `VmSwap` every
250 milliseconds. It reports a failed check without changing the running
service or the machine's swap settings. Use `--max-rss-mib 30` to compare
against the older 30 MiB criterion.

On the Raspberry Pi 4, the authenticated live-only case used **26.54 MiB peak
RSS and 0 KiB observed process swap** over 25 seconds with history and ntfy
disabled. It created no database. Reproduce the baseline with
`python scripts/history_smoke.py --live-only --seconds 25`.

A separate cumulative import probe used the same Python 3.13.5 environment.
It did not start a listener, make requests or perform a TLS handshake.

| Last import group | Cumulative peak RSS |
| --- | ---: |
| Python startup | 7.66 MiB |
| psutil and Waitress | 13.88 MiB |
| JSON, cookies and URL query parsing | 14.12 MiB |
| SQLite and SSL | 18.56 MiB |
| Bottle | 24.64 MiB |

Import order changes which group first loads shared modules. This order
isolates a useful web-layer candidate for further profiling. Full application
workloads must still validate any replacement.

### Slimmer Python runtime on the Pi

The fixed WSGI routes replace Bottle. The Linux collector reads procfs, sysfs
and route netlink directly, which removes psutil from the runtime. Neither
change alters the browser assets. The kernel measurements agreed with psutil
on the test Pi for CPU utilization, core count, RAM, swap, storage and interface
addresses.

| Workload | Duration | Peak process RSS | Observed process swap |
| --- | ---: | ---: | ---: |
| Live only, Bottle removed | 20 s | 22.82 MiB | 0 KiB |
| Live only, native Linux reads, threads and one systemd service | 20 s | 21.92 MiB | 0 KiB |
| Near-capacity history, threads and one systemd service | 65 s | 24.33 MiB | 0 KiB |
| Near-capacity history, threads, one systemd service and HTTPS alerts | 70 s | 28.12 MiB | 0 KiB |

These are per-process high-water marks. Brief subprocesses used for firmware
or systemd queries are outside these numbers. The fully enabled test checked
an automatic alert and a manual test notification against a local verified TLS
receiver. Every Python workload above still exceeds the current 20 MiB gate.

A separate temporary executable on the same Pi reached 5.59 MiB after writing
and querying 55,000 in-memory SQLite rows and 10.39 MiB after also loading
the system TLS trust store. Observed swap was zero. This lower-bound probe
had no HTTP server, monitoring loop or TLS handshake. It justifies measuring
a compiled backend next without promising a production memory figure.

### Compiled backend prototype on Pi ARM64

The Go prototype served the same dashboard and authenticated APIs. The
final test used a near-capacity SQLite database, process and thread rankings,
an active systemd service, Pi firmware metrics, HTTPS with certificate
verification and a test token, and an automatic RAM rule. It polled every
five seconds, checked repeated HTTPS test deliveries and verified that a
normal SIGTERM stop flushed pending history.

| Prototype run | Duration | Peak process RSS | Observed process swap |
| --- | ---: | ---: | ---: |
| First build | 70 s | 15.20 MiB | 0 KiB |
| Repeated tests before replacing systemctl | 125 s | 15.36 MiB | 0 KiB |
| Direct systemd D-Bus, repeated HTTPS tests | 125 s | 15.86 MiB | 0 KiB |

The final run completed four test deliveries and the automatic alert against
an isolated HTTPS receiver. Its history held 55,948 rows and used 7.96 MiB of
disk space before shutdown. The 20 MiB process gate passed with 4.14 MiB
of headroom. It applied no system-wide swap or memory settings.

A separate small native wrapper measured 7.95 MiB peak RSS for `systemctl`
and 0.98 MiB for `vcgencmd` on this Pi. Direct D-Bus removes `systemctl` from
the prototype. The main process RSS numbers exclude the short firmware
helper. The helper measurement comes from a separate run. See
[prototype build and test commands](../native/README.md).

### Dashboard preview with one-second live sampling

A 70-second ARM64 check kept the normal service untouched and used a
temporary instance. It polled live metrics every second and refreshed archived
chart data and the process list every five seconds. The test enabled threads,
one systemd service, per-core SQLite history at five seconds, a near-capacity
history database, automatic alarms and two verified local HTTPS test
notifications. The Go process reached **15.88 MiB peak RSS and 0 KiB observed
process swap**. This was an acceptance smoke test. The first-release soak
test remains pending.

### Installed wheel smoke checks

The local preview wheels were installed offline into fresh virtual
environments on AMD64 Linux and the ARM64 Raspberry Pi. Both checks ran setup,
confirmed that a second setup preserved credentials, loaded the packaged
dashboard, signed in and read live metrics with history and ntfy disabled.
The installed launcher used `exec`, leaving only the native server process.
The installed live-only server reached 13.58 MiB peak RSS on AMD64 and
12.33 MiB on the Pi, with 0 KiB observed process swap on both. These were short
installation checks. The first-release soak test remains pending.

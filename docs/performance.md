# Development measurements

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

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

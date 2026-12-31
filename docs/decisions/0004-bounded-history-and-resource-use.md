# Bounded history and resource use

Status: accepted.

Use one shared system sampler for live metrics, SQLite history and alerts.
Collect process and thread details and interface addresses while a client
polls the dashboard. Keep network counters, core and service metrics and
firmware observations on their regular schedule. Check local package updates
on demand and cache the result.

In the Pi standby profile, background garbage collection accounted for about
58% of sampled CPU time. Process enumeration was the most expensive part of
sampling. Limit default Go scheduler parallelism to two slots on
ARM64, while honoring an explicit environment override. Keep the 9 MiB
Go memory target on ARM64. This is a runtime tuning value. The acceptance
budget measures peak process RSS and process swap.

Enable the standard history fields and per-core recording in new profiles.
Batch SQLite writes, cap file size, and prune older rows for retention.
Reuse unchanged chart results with ETags, group queries into bounded time
buckets and encode JSON exports in a bounded buffer.

Verify the changes on a 1 GiB Raspberry Pi 4 with the combined HTTPS,
history and notification workload. See the [current benchmarks](../performance.md)
and [history behavior](../history.md).

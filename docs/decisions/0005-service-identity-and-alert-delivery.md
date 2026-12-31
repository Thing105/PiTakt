# Service identity and alert delivery

Status: accepted.

Track watched systemd units by their unit identity. Resolve a process to its
actual unit when possible and avoid using the PID or its parent user manager
as the watch key. Read service counters from the unit cgroup. Express
process, thread and service CPU relative to total host CPU capacity. Record
GPU and graphics memory separately and keep them off by default.

Support ntfy and a custom HTTP API in parallel. Each destination has a
bounded queue. Evaluate and enqueue automatic alerts ahead of SQLite writes.
Keep a pending transition when its queue is full and deliver the alarm
before its recovery. Protect tokens in the private profile and require HTTPS
for their transport. Use local receivers and synthetic readings to verify
delivery and resource use.

See the [alert guide](../ntfy.md), [history format](../history.md) and
[architecture](../architecture.md).

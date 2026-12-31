# Optional history

Fresh native installations enable SQLite for the standard system metrics and
individual CPU cores. Change recording in **Settings** and restart the native service to apply
recording, interval or retention changes. The recorder uses the latest live
sample at each history interval. CPU, RAM,
swap and storage samples are percentages. Temperature is in degrees Celsius.
Optional network fields store aggregate download and upload rates in bytes per
second. Missing measurements are stored as null. Disabled fields no longer
collect new values and are omitted from API responses.

The database is `history.sqlite` in the data directory. PiTakt attempts to
commit the first observation immediately. Later transactions combine up to five
observations during normal operation and flush pending data after five minutes
if the batch has fewer points. PiTakt keeps at most 32 unsaved observations in
memory and backs off for 60 seconds after a failed write. A database error does
not stop live collection. PiTakt flushes pending samples when it handles
SIGTERM or Ctrl+C. A forced stop or a failed SQLite write can lose that batch.

Retention filters reads immediately and removes older points in small batches
on writes. With the default 4 KiB page size, the main SQLite file has an 8 MiB
page limit. PiTakt also prunes older rows near that limit and reuses pages.
The rollback journal may briefly use additional disk space. Disabling history
leaves the file untouched and suspends cleanup until recording resumes.

Signed-in clients can request `GET /api/history?range=1h`. Valid ranges are
`1h`, `24h`, `7d` and `30d`. The response contains an `enabled` flag,
an ordered `fields` array and `rows`. Each row starts with a Unix timestamp in
seconds, followed by one value per field. Enabled responses also provide the
effective bounds `start` and `end` and the bucket size `bucket_seconds`.
Native requests can add `cores=1` to return the latest committed per-core
sample of each populated bucket, if core recording is enabled.
Native requests can also add `services=1` to return bucketed resource
measurements for watched systemd units. Service rows contain the timestamp,
CPU percent, RAM bytes, GPU percent and graphics memory bytes. Missing
driver or cgroup data remains null. Enable GPU and graphics memory recording
independently in Settings to include those measurements.
Service CPU is a share of the whole CPU. New samples retain their logical
core count for that conversion. Older samples use the core count recorded
alongside the sample, when available, or the currently visible count.
Each response contains at most 360
buckets with averages of the committed samples and the latest timestamp in each
bucket. Buckets without any rows are omitted. Invalid ranges return HTTP 400,
concurrent history requests can return HTTP 429 and database errors return
HTTP 503. All buckets in a response use the same SQLite snapshot even while
retention removes old rows. Native chart responses include an ETag. Send it
back in `If-None-Match` on an identical query to reuse the current chart
snapshot with HTTP 304 until a recording or time-window change requires
a refresh. The live endpoint remains independent.

See the [native benchmark commands](../native/README.md) to check query
responses, retention, normal shutdown and resource use in an isolated
instance.

# Optional history

The recorder uses the latest live sample at each history interval. CPU, RAM,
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
Each response contains at most 360
buckets with averages of the committed samples and the latest timestamp in each
bucket. Buckets without any rows are omitted. Invalid ranges return HTTP 400,
concurrent history requests can return HTTP 429 and database errors return
HTTP 503. All buckets in a response use the same SQLite snapshot even while
retention removes old rows. The live endpoint remains independent.

To verify resource use on Linux, run `python scripts/history_smoke.py` from the
source checkout in an environment with the runtime dependencies installed. It
runs a separate localhost instance and checks recording, query responses,
peak RSS at or below 20 MiB and zero observed process swap during the test.
To exercise the storage cap, request 30-day history against a database
preloaded near the size limit and check SIGTERM flushing with
`python scripts/history_smoke.py --seconds 125 --near-capacity --verify-shutdown`.

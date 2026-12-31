# ntfy alerts

Open **Alerts → ntfy** in the native dashboard, enable ntfy, enter your server and a
topic you control, and save the connection. For authenticated topics, enter an
access token. Leave the token field blank to keep it on later edits. PiTakt
keeps it in the private profile and sends it only over HTTPS. A development
receiver can use unauthenticated HTTP on literal loopback addresses.
The ntfy tab links to the official Android and iOS apps. The desktop layout
also shows QR codes for both stores, generated and bundled with PiTakt.

**Send test notification** checks basic delivery. **Test enabled alerts** sends
one marked test per saved, enabled rule. Each test uses the real alarm text
with the latest value and waits three seconds before the next submission.
The count reports what ntfy accepted.

## Send to a custom API

Open **Alerts → Custom API**. Enable the destination and enter an endpoint
URL, choose POST or PUT, and optionally set retries and a Bearer token.
Both destinations can be enabled at the same time. They apply the same
saved alert rules and have separate queues and test results.

PiTakt sends `application/json` with `source`, `host`, `rule`, `state`,
`test`, `value`, `threshold`, `unit`, `message` and `timestamp`. The
timestamp is in UTC. The state is `triggered` or `recovered` for rule
events and `test` for a basic test. A test of an enabled rule has
`test: true` and includes its latest reading. Unavailable readings and
thresholds for basic tests are JSON null. Values are percentages,
degrees Celsius or numeric firmware flags, as specified by `unit`.

The endpoint should return a 2xx status to acknowledge delivery. PiTakt
does not follow redirects. HTTPS is required for Bearer tokens. HTTP can
be used without a token on private IP or loopback endpoints. Changing the
URL clears the saved token unless you enter a replacement.

## Android Push and rapid tests

On ntfy.sh, the Firebase delivery limit can affect a burst of messages. In
testing, all eight alarms were present in the topic history and only the
first five appeared as Android push notifications. The [ntfy incident
report](https://github.com/binwiederhier/ntfy/issues/2249) describes the
provider's burst limit and the distinction between publishing and Firebase
push delivery.

To receive every message from a rapid test on Android, open the topic's
subscription settings in the ntfy app and enable **Instant delivery**. This
uses a direct subscription. For ordinary, spaced-out alerts, Firebase
notifications may suffice. Keep Instant delivery enabled if rapid delivery
matters. [ntfy phone documentation](https://docs.ntfy.sh/subscribe/phone/#instant-delivery)

## Automatic rules

Enable **Send automatic alerts**, select the rules and save. Rules cover CPU
load, memory, swap, storage, CPU temperature and supported firmware flags.
A rule triggers at its threshold after the configured duration. Hysteresis
sets how far the value must fall before recovery, and cooldown limits how
often the rule can fire again. A missing measurement resets a pending trigger.
Real alerts and recovery messages include the sampled value when available.

PiTakt evaluates automatic alerts before writing the current sample to
SQLite. Each destination has an independent, bounded queue. If admission
fails because the queue is full, the rule keeps the pending event and
tries again on the next sample. An alarm stays ahead of its recovery.
PiTakt verifies TLS certificates and hostnames. A stopped process or an
endpoint that remains unavailable after its retries can still prevent
delivery.
For a privately issued ntfy server certificate, configure a trusted issuer
using the service environment's `SSL_CERT_FILE` or `SSL_CERT_DIR`.

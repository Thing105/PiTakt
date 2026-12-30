# Test the ntfy connection

PiTakt can send test messages and optional automatic alerts to the public ntfy
service or a self-hosted instance.

1. Choose a topic you control. On shared servers, use a topic with access
   restrictions if available.
2. Set `enabled = true` and your topic in the `[ntfy]` section of
   `config.toml`. Set `server` to the ntfy HTTPS base URL if you use your own
   instance. A local development receiver can use HTTP at the literal
   loopback addresses `127.0.0.1` or `::1` without a token.
3. If the topic requires authentication, stop PiTakt and run
   `pitakt ntfy-token` as the account that runs PiTakt. Use the same
   `--data-dir` option as for serving, if applicable. Enter the token at the
   hidden prompt. PiTakt stores it in the private credential file. An empty
   entry clears it.
4. Start PiTakt, sign in, and use **Send test notification** under
   **Notifications**. The status shows whether ntfy accepted the test.
   Check the subscriber separately for delivery to your phone or browser.

`priority` accepts values from 1 to 5. `retries` sets up to three retries after
the initial attempt. PiTakt retries temporary HTTP and network errors with a
bounded exponential delay and does not follow redirects. One test can run
at a time, with at least 30 seconds between attempts. The notification sends
a fixed message without hostnames, measurements, or process information.
PiTakt records a generic error if transmission fails. The token is sent only
as an authorization header over HTTPS.

PiTakt verifies TLS certificates and hostnames. On Linux systems with a hashed
CA directory, it loads the required issuer on demand. Set `SSL_CERT_DIR` to a
hashed CA directory or `SSL_CERT_FILE` to a CA bundle if the ntfy server uses
a private issuer. These settings apply to the PiTakt process.

See the [ntfy publishing documentation](https://docs.ntfy.sh/publish/).

## Automatic rules

Set `automatic = true` in the enabled `[ntfy]` section and restart PiTakt
to enable automatic alerts. Both settings default to off. Automatic rules
cover CPU utilization, RAM, swap and storage percentages, CPU temperature in
degrees Celsius and supported firmware flags. Systemd service alerts and
process summaries are planned for later work.

Use the `[rules.cpu]` section in the example configuration as a starting
point. Available rules are `cpu`, `ram`, `swap`, `disk`, `temperature`,
`critical`, `voltage` and `throttle`. Set `enabled = false` under a rule
to skip it. `duration` and `cooldown` use seconds. Numeric rules trigger at
or above `threshold` and require that condition to persist for the duration.
When `hysteresis` is greater than zero, a rule clears at or below
`threshold - hysteresis`. When it is zero, a rule clears below the threshold.
The firmware flags use threshold 1 and hysteresis 0. Temperature warning and
critical rules are evaluated independently.

A missing measurement or a long gap resets an unfinished duration. It does
not clear an open alert. With `recovery = true`, PiTakt sends a recovery only
if ntfy accepted the corresponding alert. Alerts contain fixed labels and no
raw readings, process names or host identifiers.

One background worker sends notifications and exits when the queue drains.
Up to eight items can wait for delivery. If the queue is full, PiTakt drops new
items and keeps monitoring. This queue is in memory. A complete device or
network outage can prevent PiTakt from delivering messages.

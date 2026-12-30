# ntfy alerts

Open **Alerts** in the native dashboard, enable ntfy, enter your server and a
topic you control, and save the connection. For authenticated topics, enter an
access token. Leave the token field blank to keep it on later edits. PiTakt
keeps it in the private profile and sends it only over HTTPS. A development
receiver can use unauthenticated HTTP on literal loopback addresses.

**Send test notification** checks basic delivery. **Test enabled alerts** sends
one marked test per saved, enabled rule. Each test uses the real alarm text
with the latest value and waits three seconds before the next submission.
The count reports what ntfy accepted.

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

The outgoing queue is bounded. PiTakt verifies TLS certificates and hostnames.
For a privately issued ntfy server certificate, configure a trusted issuer
using the service environment's `SSL_CERT_FILE` or `SSL_CERT_DIR`.

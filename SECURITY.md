# Security

The first release is under development. If you find a vulnerability, contact a
maintainer privately via GitHub private vulnerability reporting if enabled.
Avoid posting credentials or details of an unresolved vulnerability publicly.

PiTakt listens on loopback by default and requires an administrator password.
Optional LAN access is restricted to the configured private IPv4 subnet.
Use verified HTTPS for passwords and system or process data sent across the
network. Compare the public CA fingerprint with the setup output before
trusting a local certificate. Keep the profile, server private key and
credential files private.

Persistent HTTPS sessions are opt-in. Signing out or changing the password
revokes saved sessions. Only session token digests are stored.

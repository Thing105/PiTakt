# Local and LAN access

Status: accepted. Supersedes [0001](0001-local-http-and-sessions.md) for the
native release.

Default to loopback. Let the owner opt in to access on a configured private
IPv4 address and optional LAN hostname. PiTakt serves HTTPS directly for
that address. A new LAN profile generates its own CA. The setup page
distributes the public CA certificate and displays its fingerprint for
comparison with the installer output.

Keep HTTP sessions in memory. An opt-in remembered HTTPS session stores
an opaque token digest in the private profile. Scope remembered cookies
to the installation so recreating a profile also resets its sign-in state.
Retain the single local account, password hashing and authenticated
mutation checks from the original design.

See the [installation guide](../installation.md) and [security policy](../../SECURITY.md).

# Native runtime and installation

Status: accepted.

The Raspberry Pi memory budget and offline installation call for a small
runtime with few dependencies. Build a single unprivileged Go process for
ARM64 and AMD64 Linux. Serve bundled HTML, CSS and JavaScript. Read Linux
procfs, sysfs and network interfaces directly, with D-Bus for systemd state.
The Python implementation remains available for compatibility and tests.

Package the executable and assets in platform-specific wheels. The installer
uses pip in a private environment and enables a systemd user service. Keep
the configuration, credentials, certificates and history in a separate
profile. Update the environment in place, retaining a recovery copy until
the new service responds. Use the same version tag in the dashboard and wheel.

See the [architecture](../architecture.md) and [installation guide](../installation.md).

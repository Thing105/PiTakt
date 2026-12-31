# First public release

The proposed first public version is `v0.3.0`. Use the intended source
commit on the public default branch for its tag.

1. Review the Git history and all refs that will remain on GitHub, plus
   private-era issues, pull requests, workflow logs, artifacts and
   repository settings. Check for credentials, private host details,
   personal information, and local AI notes. Revoke exposed credentials
   before publication. Review the license and bundled notices.
2. Bring `main` to the reviewed release commit and keep `develop` available
   for subsequent work. Check that the README, installation, history,
   alerts, security, and benchmark guides render on GitHub.
3. Push the exact version tag. CI runs lint, Python and Go tests, browser
   checks, and offline wheel smoke tests on AMD64 and ARM64. The release
   job attaches both wheels, `install.sh` and `SHA256SUMS` to a draft.
4. Review the draft, its binaries and release notes. Confirm the
   visibility change and release publication separately. Set the
   repository to public and publish the draft as the latest stable
   release.
5. From a signed-out client, check the release links. On a clean ARM64
   Pi, use the README command, confirm the proposed LAN settings, and
   verify HTTPS, login, graphs, SQLite recording and service startup
   after a reboot. Check `--update` with that profile before declaring
   the public install path verified.

Tagging example for the selected release commit:

```sh
git tag -a v0.3.0 -m "PiTakt v0.3.0"
git push origin refs/tags/v0.3.0
```

Use the [installation guide](installation.md) to remove a development
installation. A fresh setup creates a new local CA. Install that public
certificate on LAN clients if using HTTPS with the new profile.

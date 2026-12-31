# Local HTTP and sessions

Status: superseded for the native release by
[0003: Local and LAN access](0003-local-and-lan-access.md).

Use Waitress with a two-thread request pool and a separate metrics sampler.
The loopback default supports local access and an HTTPS proxy or SSH tunnel
for remote use.

Use opaque session tokens stored in memory. Cookies are HttpOnly and SameSite
Strict. Set Secure when serving through HTTPS. Expire sessions server-side.
Require a custom header and JSON for mutations and keep cross-origin access
disabled. Keep a single administrator hash in a separately permissioned file.
Use the standard library PBKDF2-HMAC-SHA256 with a random salt and 600,000
iterations. Limit request sizes and login attempts.

See [OWASP password storage](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html)
and [OWASP CSRF guidance](https://cheatsheetseries.owasp.org/cheatsheets/Cross-Site_Request_Forgery_Prevention_Cheat_Sheet.html).

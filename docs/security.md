# Security

## Public access and credentials

Quote reads and public information routes are anonymous. The MCP endpoint and token-management operations require an owner Bearer token. The token page uses a secure owner cookie only for its CSRF-protected browser actions; API routes ignore cookies. Primary tokens manage an anonymous owner identity, while linked tokens are intended for separate clients. Token lists expose masked values only. Store the primary token securely and rotate it if it is lost or exposed. The current browser cookie name follows `owner_token` in `IDEA.md`. If `IDEA.md` also records `owner_token_legacy`, the server checks the canonical cookie first and accepts the legacy cookie during a bounded migration window; on valid legacy use it writes the canonical cookie and expires the old one. The window starts at the first startup with migration support, is persisted in the database, and ends after `server.tokens.cookie_max_age`; legacy cookies are ignored and cleared afterward. Invalid or revoked canonical cookies are cleared unless a valid legacy cookie can be migrated. API routes ignore both cookie names.

There are no visitor accounts or passwords. The server operator token is separate from owner tokens and is stored in `secrets.yml`. Never publish configuration, database, backup, or log directories.

## HTTP and request handling

The server treats requests as untrusted and applies request-size, concurrency, and rate limits, origin checks, CSRF protection for browser mutations, and security headers. Put public deployments behind HTTPS. The health route reports operational status and build metadata without exposing configuration or secrets. Request logs include the request method, URI, and duration, so search terms in query strings may appear in logs. When debug endpoints are explicitly enabled, they require the operator token in an `Authorization: Bearer` header; owner tokens receive `403`, and credentials in query strings are ignored.

## Public health and security endpoints

| Route | Access and purpose |
|---|---|
| `/server/healthz`, `/api/v1/server/healthz` | Public health status; responses omit configuration and secrets. |
| `/server/security`, `/api/v1/server/security` | Public security contacts, policy links, expiry, and encryption-key metadata. |
| `/.well-known/security.txt` | Canonical RFC 9116 security contact and policy file. |
| `/.well-known/pgp-key.asc` | Public encryption key, only while a public key is available. |
| `/llms.txt`, `/.well-known/llms.txt` | Public API, MCP, and capability discovery information. |

The canonical security contact file is `/.well-known/security.txt`; the legacy `/security.txt` path returns 404. The file includes the configured GitHub private reporting URL, a time-limited report-form URL when the form is enabled, an optional email contact, a policy URL, expiration, and the public encryption-key URL when configured. It supports GET and HEAD.

## Security reporting

The public security overview is `/server/security`; its JSON mirror is `/api/v1/server/security`. The page links to the security-report form, disclosure policy, acknowledgments, and public PGP key. The contact form is reached through the security overview or a valid `security_id` link, not through general site navigation. Its API mirror is `/api/v1/server/contact`.

Submissions use single-use time-gated form tokens, CAPTCHA, content checks, duplicate suppression, per-IP/email/global limits, and configurable strike bans. Security report contact details and report bodies are encrypted at rest. Reports use the configured OpenPGP key when available; the application encryption key protects the contact fields and provides the configured fallback for report bodies.

Browser CSP and Reporting API payloads are accepted at `/api/v1/server/reports/{name}` for `csp`, `nel`, and `default`. The endpoint accepts legacy `application/csp-report` and modern `application/reports+json`, applies the API's per-IP rate limit, caps each payload at 1 MiB, and responds with an empty `204` for valid reports. It logs sanitized CSP violation fields only; report bodies are not retained or returned.

The disclosure policy covers the application and API, excludes denial-of-service testing and other harmful activity, and requests private reporting with a coordinated-disclosure window. The policy and acknowledgments are available at `/server/security/policy` and `/server/security/thanks`.

## Operator controls

The maintenance CLI provides security-report listing, metadata viewing, and status updates. It does not display decrypted report bodies. PGP key operations include generation, import, publication, rotation, export, and deletion. The private key is encrypted with the installation secret at rest. Private exports require operator authorization and use file mode `0600`. Configure publication with `web.security.keyservers` and `web.security.publish_pgp_key`; rotation re-encrypts retained PGP reports and preserves the retired encrypted key for the configured retention period.

Backups include the PGP key material, installation secret, and report records. Run `anime --maintenance backup test` to perform the dry-run key restore check and confirm that the encrypted private key decrypts successfully.

## Audit log

When audit logging is enabled, the application writes JSON Lines records to the configured audit log in the OS log directory. Records include a unique ID, a UTC timestamp with milliseconds, event category and severity, actor, result, and a SHA-256 link to the previous record. The application checks the active chain at startup and before rotation; a broken chain raises a security event while the server continues running. The `audit.anchor` file stores the prior chain hash across rotation and uses mode `0600`; the audit log uses mode `0640`. Rotation and retention follow `server.logs.audit`. Secrets, credentials, full tokens, emails, and payment-card-like values are redacted before writing. Audit files are server-side operator records and are not available through a web route.

Owner-token creation, reveal, rotation, and revocation; server lifecycle; operator events; configuration reloads; and backup and restore outcomes are recorded. CLI maintenance actions use the configured log directory even when the server is stopped.

## Discovery

`/.well-known/pgp-key.asc` is available when a public key exists. `/.well-known/acme-challenge/{token}` serves the active Let's Encrypt HTTP-01 challenge only. `/llms.txt` and `/.well-known/llms.txt` publish API and MCP discovery information. `robots.txt`, `sitemap.xml`, `/feed.xml`, and `/rss.xml` are public discovery files. Unknown `/.well-known/*` entries return `404`; no OAuth/OIDC provider metadata, WebFinger, app-association, or MTA-STS endpoint is enabled. The sitemap contains only public pages allowed by the configured crawler rules; private action routes, APIs, and the contact form are omitted.

## Tor

The application starts Tor when its binary is available and starts I2P according to `server.i2p.enabled`. Overlay hostnames are stored under the application data directory and shown on `/server/help` after publication.

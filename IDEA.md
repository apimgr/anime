## Project description

Anime is a full-stack Go web application serving anime quotes from a curated collection. It provides random quote retrieval and full quote listing through a versioned REST API, GraphQL endpoint, and a server-side rendered web UI for browsing and discovering quotes. The dataset is embedded in the binary at build time. Deployed as a single self-contained static binary.

## Project variables

project_name: anime
project_org: apimgr
internal_name: anime
internal_org: apimgr
app_name: Anime Quotes API
repo: https://github.com/apimgr/anime
license: MIT
binary: anime
client_binary: anime-cli
owner_token: anime_owner_token_qmzrjvka
owner_token_legacy: anime_owner_token_4mxwkxfqGg

## Business logic

### Homepage

- Title: Discover anime quotes
- Description: Browse a curated collection of anime quotes, search by quote, series, or character, and use the read-only API.
- Actions: `quotes` links to `/quotes`; `api-docs` links to `/server/docs/swagger`.
- Stats: `quotes` shows the actual number of embedded quotes.
- Sections, in order:
  - `explore`: feature cards `random` (random quotes, `/api/v1/random`), `collection` (browse and search, `/quotes`), and `api` (REST API documentation, `/server/docs/swagger`).
  - `quick-start`: Quick Start commands `random` and `quotes` using curl with the current server URL.


### Product scope & non-goals

**In scope:**
- Serving anime quotes via REST API and web UI
- Random quote endpoint and full listing endpoint
- Filtering/searching by quote text, anime title, or character name
- Public JSON API responses with a consistent success envelope
- Full web frontend (server-side Go templates, dark/light/auto theme, PWA, mobile-first)
- Localized server and CLI interface for English (`en`), Spanish (`es`), French (`fr`), German (`de`), Italian (`it`), and Arabic (`ar`); English is the fallback and Arabic uses right-to-left layout
- Server pages: `/server/about`, `/server/help`, `/server/healthz`, `/server/contact`, `/server/security`, `/server/security/policy`, `/server/security/thanks`, `/server/privacy`, `/server/terms`, `/server/dpo`, `/server/preferences`, `/server/preferences/tokens`, `/server/preferences/sync`
- Server security reporting pages, contact reporting, token management, and MCP connection help required by the API baseline
- Informational JSON counterparts at `/api/{api_version}/server/{about,help,privacy,terms,dpo}`
- CLI client (`anime-cli`) for fetching quotes from the terminal
- OpenAPI/Swagger documentation at `/server/docs/swagger` and machine-readable OpenAPI JSON at `/api/{api_version}/server/swagger` (`/api/swagger` alias)
- GraphQL explorer at `/server/docs/graphql` and read-only GraphQL queries at `/api/{api_version}/server/graphql` (`/api/graphql` alias)
- CLI client commands for random quote retrieval, listing, text search, and server health checks; the server URL is explicit because no official site is configured

**Non-goals:**
- No human user accounts, profiles, registration, or login. Anonymous owner tokens are still required by the API baseline for MCP access and token management.
- No admin web panel; operator settings are file-based using the configuration layout required by AI.md.
- No write or mutation API for quote data; the quote collection is read-only and embedded at build time. Template-required token management changes credential state only.
- No anime episode/character database beyond what appears in quotes
- No paid tiers or product-specific API key tiers; template-required anonymous owner tokens are credentials, not access tiers. Rate limits apply uniformly as configured by AI.md.

### Roles & permissions

There are no human user roles or accounts. Public quote reads remain anonymous; owner-token holders manage their own anonymous credential and use the authenticated MCP endpoint. Operator actions use the operator token.

| Actor | Access |
|-------|--------|
| **Anonymous visitor (browser)** | Read public pages and APIs; issue or restore an owner token and manage it only when holding the primary token |
| **Anonymous API client (curl/CLI)** | Read public quote APIs without a token; use a Bearer owner token for MCP and owner-token operations |
| **Server operator** | Uses the operator token for operator actions and edits the configuration files required by AI.md; no web management interface |

### Data model & sensitivity

**Quote record** (embedded at build time, no PII):

| Field | Type | Sensitivity |
|-------|------|-------------|
| `anime` | string — series title | Public |
| `character` | string — character name | Public |
| `quote` | string — quote text | Public |

Quote records contain no PII. Contact and security reports can contain a reporter's name, email address, reported URLs, and submitted report content. Security report bodies and researcher contact details are encrypted at rest as required by AI.md; public status pages expose only the permitted triage metadata. Owner records contain opaque identifiers and token metadata; owner tokens are stored only as SHA-256 hashes and encrypted recoverable copies, never in plaintext or logs.

The quote collection is embedded in the binary and is not stored in the runtime database. The server still uses its configured local SQLite database for application state required by the server baseline.

### Trust boundaries & external services

| Boundary | Trust level | Notes |
|----------|-------------|-------|
| Quote dataset (embedded at build) | Fully trusted | Static, embedded at compile time |
| Incoming HTTP requests | **Untrusted** | All query parameters validated |

Normal quote and health requests do not call external services. The explicit server `--update` command may check GitHub Releases. CLI discovery reads operator-provisioned local release assets from the server and CLI downloads are checksum-verified; the server does not fetch CLI binaries from GitHub. Configured SMTP, CAPTCHA, webhook, and PGP keyserver integrations are external trust boundaries; failures must not expose submitted report contents or credentials.

### Threat model & abuse cases

**Primary assets:** service availability; the embedded quote collection; operator credentials and encryption keys; anonymous owner credentials; contact and security report content and researcher contact details.

**Attacker/abuser goals:**
- DoS via high-rate requests
- Bulk scraping of the full dataset
- Theft or replay of owner/operator tokens
- Spam, malicious links, or forged reports through public contact and security forms
- Exposure of researcher identity or vulnerability details

**Defenses:**
- Rate limiting on all endpoints
- Request size limits on all inputs
- Bearer-token validation, CSRF and origin checks, CAPTCHA, report encryption, and abuse controls on applicable forms
- There are no human accounts or passwords; anonymous owner tokens are credential-only identities, not user profiles.

**Non-threats (explicitly out of scope):**
- Admin panel compromise — no admin panel exists

Owner-token lookup, expiry, and revocation must not expose whether an owner or token exists; the project has anonymous credential identities but no human accounts.

### Security decisions & exceptions

- **Public quote reads**: intentional and anonymous. The MCP endpoint requires the existing API Bearer token; owner tokens support anonymous credential management without creating human accounts.
- **CORS**: public data API supports cross-origin access by default without credentialed wildcard CORS; explicit origins are required for credentialed browser requests.

### API routes

Public quote and informational data routes are read-only. Owner-token issuance and management use the API routes below; MCP requires an API Bearer token. Browser preferences update only the caller's cookies and never change server configuration or quote data. JSON success responses use the `ok`/`data` envelope except health and JSON-RPC endpoints, which follow their documented formats. API errors use `{ "ok": false, "error": "ERROR_CODE", "message": "..." }` with optional structured `details`; the HTTP status carries the status code.

| Method | Path | Auth | Purpose and request/response |
|--------|------|------|-------------------------------|
| GET | `/api/v1/random` | None | Return one random quote in the JSON success envelope. |
| GET | `/api/v1/quotes` | None | Return quotes; optional `q`, `anime`, and `character` filters, each up to 256 characters. |
| GET | `/api/v1/stats` | None | Return collection, runtime, and aggregate request statistics in the JSON success envelope. |
### Page routes

| Method | Path | Page or action | Auth | Purpose and request/response |
|--------|------|---------------|------|-------------------------------|
| GET | `/quotes` | Page | None | Browse the embedded quote collection; optional `q`, `anime`, and `character` query fields filter results and the page renders the matching quotes. |

### UI components

| Name | Block and elements | Variants and states |
|------|--------------------|---------------------|
| Quote search | GET form with text, anime, and character fields plus a submit button | Empty, one or more filters, matching results, and no matches |
| Quote result | Article with anime and character heading and a blockquote | One result per matching embedded quote |

### JavaScript features

| File | Page or component | User action | Why HTML and CSS cannot do it |
|------|------------------|-------------|--------------------------------|
| `src/server/static/js/main.js` | GraphQL explorer | Submit a query and read the formatted response without navigating away | The explorer sends a JSON POST and renders the returned response asynchronously. |

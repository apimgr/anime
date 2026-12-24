# API reference

Anime Quotes provides public quote and information reads, browser preference
operations, anonymous owner-token management, and an authenticated MCP
endpoint. The canonical REST base is `/api/v1`. API routes do not use browser
cookies for authentication; protected routes use `Authorization: Bearer
{token}`.

## Public API and page pairs

These routes are available without a token. The paired server-rendered page is
listed when the API operation supplies data used by a browser page.

| Method | API route | Browser page | Description |
|---|---|---|---|
| GET | `/api/v1` | — | API index with the current version and canonical route list. |
| GET | `/api/v1/homepage` | `/` | Localized homepage contract: title, description, actions, statistics, sections, and quick-start commands. |
| GET | `/api/v1/random` | `/` | One random quote. |
| GET | `/api/v1/quotes` | `/quotes` | Quote collection, optionally filtered by `q`, `anime`, and `character`. Each filter is case-insensitive and limited to 256 characters. `q` searches quote text, anime, and character; the other filters match their named fields. |
| GET | `/api/v1/stats` | `/server/healthz` | Quote count, runtime, and aggregate request statistics. The health page presents the server health snapshot and its statistics. |
| GET | `/api/v1/server/about` | `/server/about` | About page content. |
| GET | `/api/v1/server/help` | `/server/help` | Help and API usage content. |
| GET | `/api/v1/server/help/mcp` | `/server/help/mcp` | MCP setup instructions and available tool information. |
| GET | `/api/v1/server/privacy` | `/server/privacy` | Privacy policy data and contact details. |
| GET | `/api/v1/server/terms` | `/server/terms` | Terms content. |
| GET | `/api/v1/server/dpo` | `/server/dpo` | Data protection contact details. |
| GET | `/api/v1/server/security` | `/server/security` | Security contacts, report links, and public key metadata. |
| GET | `/api/v1/server/security/policy` | `/server/security/policy` | Vulnerability disclosure policy. |
| GET | `/api/v1/server/security/thanks` | `/server/security/thanks` | Public researcher acknowledgments. |
| GET, POST | `/api/v1/server/contact` | `/server/contact` | GET returns the localized form descriptor and any required challenge. POST submits a report or contact message. |
| GET | `/api/v1/server/healthz` | `/server/healthz` | Health status and public-safe health details. Returns HTTP 503 for unhealthy, maintenance, or shutting-down status. |
| GET | `/api/v1/server/swagger` | `/server/docs/swagger` | OpenAPI 3.1 JSON document. |
| GET, POST | `/api/v1/server/graphql` | `/server/docs/graphql` | Read-only GraphQL query endpoint; GET accepts a `query` parameter and POST accepts a JSON `query` string. |
| GET, POST | `/api/v1/server/preferences` | `/server/preferences` | Read or update visitor-local preferences. Updates affect the caller's preference cookies only. |
| GET | `/api/v1/server/preferences/sync` | `/server/preferences/sync` | Export supported preferences as a share URL and encoded code. |
| GET | `/api/v1/server/preferences/sync/import` | `/server/preferences/sync` | Import supported values from query parameters or a `code` value and apply preference cookies. This GET intentionally updates the caller's preferences. |

The quote list and `/quotes` page accept the same filters. Neither the quote
collection nor quote content can be changed through the API.

## Response formats and errors

Normal successful JSON responses use `{ "ok": true, "data": ... }`. API
errors use `{ "ok": false, "error": "ERROR_CODE", "message": "..." }`;
optional structured context is under `details`. The HTTP status is authoritative
and is not repeated in the body. Health and GraphQL retain their documented
response formats.

API response format follows this priority: a `.txt` route is always plain text;
an explicit `Accept: application/json` selects JSON; `Accept: text/plain`
selects plain text; recognized HTTP tools and text browsers get plain text when
there is no explicit format; all other requests default to JSON. JSON takes
priority over plain text when both are accepted. Matching uses complete media
types, so `application/jsonp` does not count as JSON.

Plain-text errors use `ERROR: {code}: {message}`. Plain-text successes begin
with `OK: {message}`, followed by the response data.

## Owner-token operations

Token management requires no human account. The owner-token page is
`/server/preferences/tokens`; its browser actions use the secure owner cookie
and CSRF protection. API operations use Bearer credentials. The public token
page is an exception to the usual page/API JSON pairing: token operations are
Bearer-only, so the page itself has no JSON data endpoint.

| Method | API route | Authentication | Description |
|---|---|---|---|
| GET, POST | `/api/v1/server/preferences/tokens` | Primary owner Bearer | Read the masked token list or create a linked token. |
| POST, DELETE | `/api/v1/server/preferences/tokens/primary` | POST: none; DELETE: primary owner Bearer | Issue a primary owner token, or revoke the owner and all linked tokens. Revocation requires confirmation of the token's final four characters. |
| POST | `/api/v1/server/preferences/tokens/primary/reveal` | Primary owner Bearer | Reveal the primary token. |
| POST | `/api/v1/server/preferences/tokens/primary/rotate` | Primary owner Bearer | Rotate the primary token. |
| PATCH, DELETE | `/api/v1/server/preferences/tokens/{id}` | Primary owner Bearer | Rename a linked token or change its expiry, or revoke it. |
| POST | `/api/v1/server/preferences/tokens/{id}/reveal` | Primary owner Bearer | Reveal a linked token. |
| POST | `/api/v1/server/preferences/tokens/{id}/rotate` | Primary owner Bearer | Rotate a linked token. |

Token values are returned only by issue, restore, reveal, and rotation actions;
list responses never include a token value.

## Machine and operational endpoints

These routes are API-only, conditional, or intended for integrations rather
than paired browser pages.

| Method | Route | Authentication / availability | Description |
|---|---|---|---|
| GET | `/api/autodiscover` | Public; unversioned by design | CLI release and API discovery metadata, requested before the client knows the API version. |
| GET | `/api/v1/cli/binaries/{file}` | Public unless binary-download auth is configured | Download a supported CLI binary whose digest matches the server manifest. |
| GET | `/api/v1/server/auth/check` | Operator or owner Bearer | Side-effect-free credential check; returns the recognized token kind. |
| POST | `/api/v1/server/mcp` | Owner Bearer required | MCP Streamable HTTP JSON-RPC endpoint. `/api/mcp` and `/mcp` are direct aliases. |
| POST | `/api/v1/server/reports/{name}` | Public; rate-limited per IP | Browser CSP, NEL, and other reporting intake. Accepts `application/csp-report` or `application/reports+json`; does not echo report data. |
| GET | `/api/v1/server/metrics[/prometheus|/grafana|/loki]` | Metrics enabled; matching metrics service Bearer token unless unauthenticated access is explicitly configured | Prometheus metrics, Grafana dashboard, or sanitized Loki access stream. These are internal operational routes and are not in the public OpenAPI document. |

## Plain-text formats and aliases

The API has explicit plain-text endpoints for the quote, statistics, and
health responses:

| Method | Route | Description |
|---|---|---|
| GET | `/api/v1/random.txt` | Random quote as plain text. |
| GET | `/api/v1/quotes.txt` | Quote list as plain text. |
| GET | `/api/v1/stats.txt` | Statistics as plain text. |
| GET | `/api/v1/server/healthz.txt` | Health response as plain text. |

The allowed direct aliases mount the same handler as their canonical route;
they do not redirect:

| Alias | Canonical route |
|---|---|
| `/api/healthz` | `/api/v1/server/healthz` |
| `/api/swagger` | `/api/v1/server/swagger` |
| `/api/graphql` | `/api/v1/server/graphql` |
| `/api/mcp`, `/mcp` | `/api/v1/server/mcp` |
| `/api/metrics[/prometheus|/grafana|/loki]` | `/api/v1/server/metrics[/prometheus|/grafana|/loki]` |

Canonical routes are versioned. `/api/autodiscover` is the only unversioned
discovery route; `/api/metrics` aliases are internal operational routes.

### GraphQL examples

```sh
curl -q -LSsf 'https://example.com/api/v1/server/graphql?query=%7BrandomQuote%7Banime%20character%20quote%7D%7D'
```

POST accepts `application/json`:

```json
{
  "query": "{ randomQuote { anime character quote } }"
}
```

The GraphiQL browser page uses the canonical `/api/v1/server/graphql` route.
Its text-browser fallback submits a native GET form with a `query` textarea.

## Browser pages

The public server-rendered pages are `/`, `/quotes`, `/server/about`,
`/server/help`, `/server/help/mcp`, `/server/healthz`, `/server/preferences`,
`/server/preferences/tokens`, `/server/preferences/sync`, `/server/contact`,
`/server/privacy`, `/server/terms`, `/server/dpo`, `/server/security`,
`/server/security/policy`, `/server/security/thanks`,
`/server/security/report/{tracking_id}`, `/server/docs/swagger`, and
`/server/docs/graphql`. `/server` redirects to `/server/about`. `/healthz` is
an optional direct alias for the health page when
`server.healthz.root.enabled` is true.

The one-shot security report status page requires its single-use status token
and has no API mirror. Cookie-authenticated browser actions are forms, not
Bearer API routes; they include preference, token, contact, and consent
operations.

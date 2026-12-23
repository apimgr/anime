# AI.md Compliance Audit

## Findings

### Health response contract — fixed

Frontend HTML and text responses now use request-language date layouts and the
configured server timezone, with UTC normalization for Tor requests. API
timestamps are whole-second RFC 3339 UTC. Health output includes fixed
degraded-reason labels and maintenance state, and all output paths retain the
shared health snapshot.

### Health HTML and runtime state — implementation updated, final gate pending

The health page renders project identity, runtime and feature status, restart
guidance, degraded reasons, maintenance guidance, and self-healing counters.
Critical database or disk failures enter maintenance; health probes retry on
the configured interval, perform disk-pressure cleanup, and recover when
checks pass. Maintenance lifecycle notification and audit wiring, persisted
operator-restart recovery state, and cross-file DNS alias-conflict handling
have been implemented with focused tests. The final full test gate must pass
before these changes are considered verified.

### Health labels and localized rendering — fixed

Health labels and date layouts are present in all six shipped locales. Tests
cover HTML health rendering for each locale and frontend curl negotiation.

### GitHub Pages workflow — fixed, verification pending

Added `.github/workflows/docs.yml` following AI.md PART 30. Build runs on
documentation changes and manual dispatch; Pages upload/deploy is gated by
`DOCS_PAGES == 'true'`.

### CI public-site URL and version handling — fixed, verification pending

Updated GitHub Actions, Gitea, Forgejo, GitLab, and Jenkins pipelines to apply
the first-line `site.txt` precedence, validate non-empty public-site URLs,
and normalize leading `v` or `V` from GitLab tag versions.

### CLI server resolution — fixed, verification pending

Added `DOMAIN`/`PORT` and embedded `OfficialSite` candidates, autodiscover
identity validation, and the specified persistence rules. `/api/autodiscover`
now identifies the project with `name: anime`.

### API documentation pages — open

`/server/docs/swagger` is currently a static route summary in
`src/server/templates/info.html`, not the interactive Swagger UI required by
AI.md PART 16. `/server/docs/graphql` is a GET form and result area, not the
required GraphiQL tool. The required pinned local vendor assets, dedicated
`static/js/docs-{tool}.js` startup files, `<noscript>` cards, and server-rendered
text-browser fallbacks are absent. The GraphQL form and its client script use
`/api/graphql` instead of the specified canonical versioned endpoint in the
no-JavaScript fallback contract.

### Documentation host link — open

`https://apimgr-anime.readthedocs.io/` returned HTTP 404 during this audit.
AI.md PART 29 says an unanswered docs host is unconfigured and requires omitting
the README badge and all other docs-URL links while keeping the predictable
default in `mkdocs.yml`. The README badge has been removed, but
`docs/index.md` still links to the unanswered URL.

### Homepage API documentation — open

`GET /api/v1/homepage` is registered in `src/server/server.go` and has a
canonical data contract in AI.md PART 14, but it is absent from the route table
in `docs/api.md`. `README.md` already documents it.

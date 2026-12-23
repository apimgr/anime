# AI.md Compliance Audit

## Findings

### Health response contract — fixed

Frontend HTML and text responses now use request-language date layouts and the
configured server timezone, with UTC normalization for Tor requests. API
timestamps are whole-second RFC 3339 UTC. Health output includes fixed
degraded-reason labels and maintenance state, and all output paths retain the
shared health snapshot.

### Health HTML and runtime state — partially fixed

The health page renders project identity, runtime and feature status, restart
guidance, degraded reasons, maintenance guidance, and self-healing counters.
Critical database or disk failures enter maintenance; health probes retry on
the configured interval and recover when checks pass. Disk-pressure cleanup,
maintenance notifications/audit events, and alias-conflict detection remain
unfinished in `TODO.AI.md`.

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

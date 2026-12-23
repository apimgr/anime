# AI.md Compliance Audit

## Findings

### Health response contract — unresolved

`/server/healthz` does not select the frontend human-readable text layout for
`Accept: text/plain` or curl/wget clients. The API text formatter emits one
line per overlay feature but its status, hostname, `provider`, and `state`
fields still need verification against PART 13 after the current edits.

### Health HTML and state handling — unresolved

The health page does not yet meet PART 13's required project header, separate
version/runtime sections, conditional maintenance/restart guidance, localized
timestamp rendering, and feature-list structure. Overall status precedence
does not include shutdown, maintenance, or pending restart.

### Health labels — unresolved

The health template contains hardcoded Tor, I2P, and GeoIP labels, and dataset
label lookup uses `info.health.check.*` rather than the specified
`health.check.*` and `health.check_kind.*` keys.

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

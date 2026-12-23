# Unfinished AI.md Requirements

- Complete PART 13 health response behavior: add the human-readable frontend
  text layout for `/server/healthz` and `/healthz`, including curl/wget
  negotiation, localized labels/timestamps, readable uptime and counts, and
  maintenance/restart guidance where present.
- Complete PART 13 health HTML structure and state handling: add the project
  header, separate version/runtime sections, conditional maintenance/restart
  guidance, required localized section/check labels, and overall status
  precedence for shutdown, maintenance, unhealthy, degraded, restart-required,
  and healthy states.
- Replace hardcoded Tor, I2P, and GeoIP health labels with translated labels,
  and use the specified `health.check.*` / `health.check_kind.*` dataset
  translation keys.

# Unfinished AI.md Requirements

- Detect and preserve `config_conflict` when conflicting legacy aliases cannot
  be resolved by a canonical value. The current configuration merger resolves
  keys by file order and does not retain enough source information to report
  this safely.
- Complete maintenance recovery actions and lifecycle notifications. Health
  probes now retry database and disk checks using the configured interval and
  attempt limit, but disk-pressure cleanup, maintenance enter/recovery email,
  and the corresponding audit events are not wired to this runtime state.

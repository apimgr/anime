# Configuration Rules (PART 5, 6, 12)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never commit runtime configuration or secrets.
- Never place YAML comments on the same line as a setting; comments go above it.
- Never expose a configuration mutation API or web admin when the spec requires file-based configuration.

## CRITICAL - ALWAYS DO
- Use the exact configuration paths and precedence in AI.md.
- Generate first-run config and secrets with restrictive permissions.
- Validate paths and values; invalid values fall back or fail as specified.
- Watch supported config files and retain last-known-good configuration on parse failures.
- Keep operator settings file-based and secrets in the separately permissioned secrets file.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Where are operator settings changed? | Config files only. | PART 5 |
| What is config precedence? | Flags, env, config files, embedded defaults as specified. | PART 5 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| Drop-in | Ordered YAML area file merged with server config. |
| Secrets file | Private config file holding credentials. |

## QUICK REFERENCE
Read the relevant schema and merge rules before changing settings or defaults.

---
For complete details, see AI.md PART 5, 6, 12

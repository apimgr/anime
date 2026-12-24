# Backend Rules (PART 9, 10, 11, 31)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never use unparameterized SQL, destructive schema changes, or store raw credentials/tokens.
- Never log secrets, report bodies, or sensitive personal data.
- Never trust client-supplied paths, proxy headers, or network data without validation.
- Never require Tor or I2P for the core server to run.
- Never store bearer tokens in plaintext; persist SHA-256 token hashes and compare credentials in constant time.

## CRITICAL - ALWAYS DO
- Use idempotent schema setup and bounded connection pools.
- Apply the required security middleware, rate limits, request limits, audit logging, and encryption.
- Treat GeoIP as a risk signal only and honor privacy constraints.
- Support Tor auto-detection and the specified I2P runtime defaults.
- Keep sensitive values out of logs and public health output.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Default database? | SQLite for single-node deployments. | PART 10 |
| Are overlay daemons required? | No; core service remains available without them. | PART 31 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| PII | Personal information requiring restricted handling. |
| Overlay | Tor or I2P access path. |

## QUICK REFERENCE
Security controls are baseline requirements and must be exercised in tests.

---
For complete details, see AI.md PART 9, 10, 11, 31

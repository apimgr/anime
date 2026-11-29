# Feature Rules (PART 17, 18, 19, 20, 21, 22)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never send notifications with secrets or unencrypted security-report contents.
- Never run overlapping scheduler work without the specified lock and history behavior.
- Never treat GeoIP as a sole authorization or blocking decision.
- Never place backup passwords or unredacted secrets in archives or logs.
- Never install an update without checksum verification and lifecycle-safe replacement.

## CRITICAL - ALWAYS DO
- Keep notification providers modular, disabled by default unless specified, and failure-safe.
- Register feature health and metrics as prescribed.
- Make backup, restore, retention, and update operations bounded and recoverable.
- Use the configured scheduler and maintenance contracts.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Is GeoIP an access gate? | No, it is a risk signal. | PART 19 |
| How are updates trusted? | Verify checksums before installation. | PART 22 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| Maintenance task | Scheduled or explicitly invoked background operation. |
| Backup | Recoverable archive with specified integrity protections. |

## QUICK REFERENCE
Feature configuration, health, metrics, tests, and docs must stay aligned.

---
For complete details, see AI.md PART 17, 18, 19, 20, 21, 22

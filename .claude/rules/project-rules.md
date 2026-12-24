# Project Rules (PART 2, 3, 4)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never commit credentials, runtime configuration, generated site output, or build artifacts.
- Never invent project identity values or an official website.
- Never use project name instead of the stable internal name for on-disk paths.

## CRITICAL - ALWAYS DO
- Keep licensing and attribution compliant with the approved dependency rules.
- Keep source under `src/`, tests under `tests/`, and documentation under `docs/`.
- Resolve project variables from IDEA.md before remote or path fallbacks.
- Use OS-specific config, data, cache, log, and runtime paths as specified.
- Keep the required root files and directory names aligned with PART 3; runtime and generated artifacts stay outside the checkout.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Where is project identity defined? | IDEA.md project variables. | PART 3 |
| Which identity is stable on disk? | internal_name and internal_org. | PART 3, 4 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| project_name | Mutable user-facing repository and binary name. |
| internal_name | Stable on-disk identity. |

## QUICK REFERENCE
Keep code, generated artifacts, and runtime data in their prescribed locations.

---
For complete details, see AI.md PART 2, 3, 4

# Testing Rules (PART 28, 29, 30)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never run tests, builds, linters, or project binaries on the host.
- Never use the repository for runtime/test data or leave project containers running.
- Never treat route tests as a substitute for requested browser-level page verification.
- Never leave docs, translations, or examples stale after changing behavior.

## CRITICAL - ALWAYS DO
- Run the required wrapped `make test` gate after reviewing the complete change set.
- Keep unit tests adjacent to source and enforce the project coverage threshold.
- Run full OS and browser suites explicitly when the change requires them.
- Keep ReadTheDocs, MkDocs, README, API docs, and locale key sets current.
- Meet the required accessibility, RTL, translation parity, and server-rendering rules.
- Keep browser E2E on-demand and out of the commit gate; run it explicitly when the task requires page verification.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| What runs before every commit? | `make test` quality gates plus basic binary checks. | PART 25, 28 |
| Are browser E2E tests automatic? | No, they run explicitly when required. | PART 28 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| Phase 1 | Toolchain, unit-test, coverage, and lint gate. |
| Phase 2 | Explicit compiled-binary, OS, and browser validation tiers. |

## QUICK REFERENCE
Use project-scoped temp paths, capture long runs, and clean exact resources created.

---
For complete details, see AI.md PART 28, 29, 30

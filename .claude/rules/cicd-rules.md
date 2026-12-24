# CI/CD Rules (PART 27)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never use mutable action tags, workflow-wide write permissions, or secrets in logs.
- Never use Makefile targets in CI.
- Never claim a local workflow parse is equivalent to a real provider run.

## CRITICAL - ALWAYS DO
- Keep provider workflows aligned for the same platforms, quality gates, artifacts, and release behavior.
- Pin third-party actions to verified full commit SHAs.
- Run security scanning and fail on prohibited findings.
- After every push that triggers CI, inspect the real run and fix failures before completion.
- Keep GitHub, GitLab, Gitea, Forgejo, and Jenkins definitions aligned with the project's actual build and test commands.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Workflow default permissions? | Read-only; grant narrow job permissions. | PART 27 |
| When are release workflows added? | After code and local quality gates pass. | PART 27 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| Action pin | Immutable full commit SHA for a third-party action. |
| Devel build | Build identity based on the short commit ID. |

## QUICK REFERENCE
Validate workflow syntax, commit, push, then check the provider's triggered run.

---
For complete details, see AI.md PART 27

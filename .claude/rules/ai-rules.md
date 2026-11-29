# AI Assistant Rules (PART 0, 1)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never guess at product behavior, skip the relevant AI.md section, or claim verification that was not performed.
- Never modify AI.md; fix IDEA.md when it conflicts with the specification.
- Never leave a discovered defect only in conversation. Fix it or track project work in TODO.AI.md; template defects belong only in the parent TODO.API.md.
- Never use host Go tools or run project binaries on the host.

## CRITICAL - ALWAYS DO
- Read the relevant AI.md PART and current file before editing; search for reusable behavior first.
- Keep IDEA.md as product requirements and AI.md as implementation authority.
- Verify behavior with real project checks and fix failed checks before reporting completion.
- Preserve existing work and keep changes inside the repository unless explicitly authorized otherwise.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Which file wins, AI.md or IDEA.md? | AI.md; correct IDEA.md. | PART 0 |
| Where do AI.md defects go? | Parent TODO.API.md only. | PART 0, TODO Hygiene |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| PART | A numbered implementation section in AI.md. |
| Source of truth | AI.md for HOW; IDEA.md for WHAT. |

## QUICK REFERENCE
Read → search → edit narrowly → verify → update task tracking.

---
For complete details, see AI.md PART 0, 1

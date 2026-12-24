# Makefile Rules (PART 25)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never invoke Go build or test commands on the host.
- Never use Makefile targets in CI workflows.
- Never write runtime/test data into the source tree.

## CRITICAL - ALWAYS DO
- Use `casjaysdev/go:latest` in bounded, named, resource-limited Docker runs.
- Mount project-scoped Go build cache and shared module cache, creating directories first.
- Keep the fixed Makefile target names and make test run the prescribed gates and basic binary tier.
- Keep version precedence and build metadata consistent with AI.md.
- Keep cross-platform release artifacts under the prescribed project-scoped output directory, never the checkout.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Does CI call `make`? | No; CI spells out its own toolchain commands. | PART 25, 27 |
| Where do build outputs go? | `binaries/` and `releases/`. | PART 25 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| Toolchain container | Isolated container that runs Go build and quality tools. |
| Basic tier | Binary checks included by `make test`. |

## QUICK REFERENCE
One bounded toolchain container per Makefile phase; capture long runs in project temp.

---
For complete details, see AI.md PART 25

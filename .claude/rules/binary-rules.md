# Binary Rules (PART 7, 8, 32)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never build, run, or test Go binaries directly on the host.
- Never enable CGO or add an undocumented runtime dependency.
- Never use short CLI flags other than `-h` and `-v`.
- Never use a non-CSPRNG source for security-sensitive identifiers or tokens.

## CRITICAL - ALWAYS DO
- Build server and required client as static binaries with CGO disabled.
- Keep CLI parsing, color, language, version, and error behavior consistent with AI.md.
- Provide the required client commands, TUI, and shell completions.
- Exercise compiled binaries in Docker or Incus only.
- Keep the required server and client command behavior consistent across supported operating systems.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Is a client required? | Yes, every project ships `{project_name}-cli`. | PART 32 |
| Where are builds run? | Docker toolchain image through Makefile. | PART 7, 25 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| Debug binary | Unstripped development build. |
| Release binary | Stripped production artifact. |

## QUICK REFERENCE
Use Makefile targets for builds; keep binary execution isolated.

---
For complete details, see AI.md PART 7, 8, 32

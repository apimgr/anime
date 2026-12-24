# API Rules (PART 13, 14, 15)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never retain project-owned legacy routes or add undocumented aliases.
- Never return internal errors, secrets, or sensitive report data to callers.
- Never accept unsafe proxy or forwarded-address headers outside configured trust.

## CRITICAL - ALWAYS DO
- Keep routes versioned, documented, and consistent with IDEA.md and generated OpenAPI.
- Do not invent endpoint contracts: implement IDEA.md routes only when their full contract is specified.
- Use the standard success envelope, RFC 7807 errors, request IDs, and negotiated formats.
- Apply middleware in the order required by AI.md.
- Serve TLS and certificate automation according to the configured SSL contract.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Who owns route inventory? | IDEA.md lists project routes; AI.md defines the contract. | PART 14 |
| What represents an API error? | RFC 7807 problem response. | PART 14 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| Compatibility route | Route required to interoperate with an external contract. |
| Health status | Stable service state and public-safe checks. |

## QUICK REFERENCE
Update route contracts, OpenAPI, tests, and docs together.

---
For complete details, see AI.md PART 13, 14, 15

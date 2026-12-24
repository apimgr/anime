# Docker Rules (PART 26)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never bypass the prescribed `tini → entrypoint.sh → app` startup chain.
- Never publish host ports on all interfaces or use fixed nonstandard exposed ports.
- Never put runtime test data in repository-relative volumes.

## CRITICAL - ALWAYS DO
- Use multi-stage images, static binaries, minimal runtime dependencies, and required health checks.
- Keep production, development, and test Compose behavior distinct and use named project networks.
- Use resource limits and exact project-scoped names for test containers.
- Keep OCI annotations in build-time metadata as specified.
- Keep runtime mounts, generated configuration, and test artifacts out of the source checkout.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| What starts the application? | tini, then entrypoint.sh, then the app. | PART 26 |
| How are host ports bound? | `172.17.0.1` and a random port in the specified range. | PART 26 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| Runtime image | Minimal image that runs the built application. |
| Rootfs overlay | Build-time filesystem additions under `docker/rootfs/`. |

## QUICK REFERENCE
Build locally without publishing; CI owns multi-arch publishing.

---
For complete details, see AI.md PART 26

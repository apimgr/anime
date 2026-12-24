# Service Rules (PART 23, 24)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never run service installation or host-affecting lifecycle tests on the development host.
- Never keep elevated privileges longer than the prescribed setup and bind operations.
- Never write service files with unvalidated paths or unsafe permissions.

## CRITICAL - ALWAYS DO
- Drop privileges before initializing the application where required.
- Detect and support only the service managers and account models specified by AI.md.
- Test install, lifecycle, and uninstall behavior in isolated OS environments.
- Preserve graceful shutdown and supervised update restart semantics.
- Keep installation, upgrade, rollback, and removal behavior explicit for each supported service manager.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Where are service tests run? | Incus test environments. | PART 23, 28 |
| Does service startup remain foregrounded? | Yes for service and container starts. | PART 23 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| Service manager | Native init/service supervisor for the operating system. |
| Privilege drop | Transition to the configured unprivileged service identity. |

## QUICK REFERENCE
Keep each OS-specific service implementation isolated and lifecycle-tested.

---
For complete details, see AI.md PART 23, 24

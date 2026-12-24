# Frontend Rules (PART 16)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never replace required server-rendered pages with client-only rendering.
- Never add inline styles, inline event handlers, or inline executable scripts.
- Never let a page bypass the shared shell, theme, security, accessibility, or no-JS requirements.

## CRITICAL - ALWAYS DO
- Keep every required page server-rendered, mobile-first, and WCAG 2.1 AA accessible.
- Use the shared design tokens, page shell, navigation, error templates, and components.
- Use the layered `common.css`, `components.css`, and `public.css` architecture; generate configuration-dependent runtime CSS instead of storing it.
- Preserve usability without JavaScript except for the explicitly interactive API explorers.
- Verify pages at the viewports, themes, and states specified in AI.md.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Default theme? | Dark, with light and automatic modes. | PART 16 |
| Does the UI require JavaScript? | No, except interactive Swagger/GraphQL tools. | PART 16 |

## TERMINOLOGY
| Term | Meaning |
|------|---------|
| Server-rendered | HTML assembled by server templates before response. |
| Shared shell | Common page chrome and structure for server pages. |

## QUICK REFERENCE
All pages, including errors, share navigation and accessible theme-aware structure.

---
For complete details, see AI.md PART 16

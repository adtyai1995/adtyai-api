---
name: vercel-react-best-practices
description: React 19 SPA performance optimization guidelines adapted from Vercel Engineering for ADTY AI's Rsbuild + TanStack Query/Router + Zustand frontend. Use when writing, reviewing, or refactoring React components, client data fetching, bundle size, rendering behavior, or JavaScript hot paths.
---

# React SPA Best Practices (ADTY AI Profile)

Use this skill for React 19 client-side performance work in `web/` (Rsbuild 2 SPA, TanStack Router/Query/Table, Zustand, Base UI, Tailwind CSS 4). Next.js, RSC, Server Actions, SSR hydration, and SWR sections have been pruned from `references/full-guide.md`. Do not read the entire guide by default.

## Workflow

1. Identify the relevant performance area from the task or code under review.
2. Search `references/full-guide.md` for the matching section or rule heading.
3. Read only the relevant section before changing or reviewing code.
4. Prioritize higher-impact categories before lower-impact micro-optimizations.

## Priority Order

1. **Eliminating waterfalls**: deferring `await`, dependency-based parallelization, `Promise.all()` for independent client requests.
2. **Bundle size optimization**: avoiding barrel imports, conditional module loading, lazy-loading heavy components/libraries via `React.lazy` + `Suspense` / dynamic `import()`, preloading on user intent.
3. **Client-side data & browser APIs**: deduplicating global event listeners, passive scroll listeners, TanStack Query request deduplication, versioned & minimal `localStorage`.
4. **Re-render optimization**: derived state, effect dependencies, memo boundaries, functional state updates, lazy state initialization, transitions, refs.
5. **Rendering performance**: animating SVG wrappers, `content-visibility`, static JSX hoisting, SVG precision, `<Activity>`, explicit conditional rendering, `useTransition`.
6. **JavaScript performance**: avoiding layout thrashing, index maps, loop caching, single-pass iterations, early returns, hoisted RegExp, `Set`/`Map` lookups, `toSorted()`.
7. **Advanced patterns**: one-time app initialization, stable callback refs, `useEffectEvent`.

## Reference

- Pruned SPA guide: `references/full-guide.md`
- Original upstream project: https://github.com/vercel-labs/agent-skills/tree/main/skills/react-best-practices

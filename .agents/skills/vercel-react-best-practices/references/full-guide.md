# React SPA Best Practices (ADTY AI Profile)

**Distilled from Vercel Engineering React Best Practices for ADTY AI's SPA stack (`React 19 + Rsbuild 2 + TanStack Router/Query/Table + Zustand + Base UI + Tailwind CSS 4`).**

> Next.js, RSC, Server Actions, SSR hydration, and SWR sections are excluded.

---

## Table of Contents

1. [Eliminating Waterfalls](#1-eliminating-waterfalls) — **CRITICAL**
2. [Bundle Size Optimization](#2-bundle-size-optimization) — **CRITICAL**
3. [Client-Side Data & Events](#3-client-side-data--events) — **MEDIUM-HIGH**
4. [Re-render Optimization](#4-re-render-optimization) — **MEDIUM**
5. [Rendering Performance](#5-rendering-performance) — **MEDIUM**
6. [JavaScript Performance](#6-javascript-performance) — **LOW-MEDIUM**
7. [Advanced Patterns](#7-advanced-patterns) — **LOW**

---

## 1. Eliminating Waterfalls

Waterfalls compound full network RTTs on every sequential `await`.

### 1.1 Defer `await` Until Needed

Move `await` inside the branch that actually consumes the result so early-return paths pay zero latency.

```ts
async function handleAction(id: string, skip: boolean) {
  if (skip) return { skipped: true }
  const data = await fetchRecord(id)
  return processRecord(data)
}
```

### 1.2 Parallelize Independent Operations (`Promise.all` / TanStack Query)

Start independent fetches together instead of awaiting sequentially. In React components, prefer parallel `useQuery` / `useQueries` hooks (or `queryClient.prefetchQuery` in TanStack Router route loaders) rather than chained `useEffect` fetches.

```ts
// Start dependent chain early while independent fetch runs concurrently
const userPromise = fetchUser()
const profilePromise = userPromise.then((u) => fetchProfile(u.id))
const [user, config, profile] = await Promise.all([
  userPromise,
  fetchConfig(),
  profilePromise,
])
```

---

## 2. Bundle Size Optimization

### 2.1 Avoid Barrel File Imports

Import directly from concrete submodules for large icon/utility packages when barrel exports pull unused modules into the chunk graph; keep `lucide-react` icon imports explicit and avoid wildcard `import *`.

### 2.2 Lazy-Load Heavy Components & Libraries

Split heavy editors (`@codemirror/*`), charts (`@visactor/vchart` via `web/src/lib/vchart-core.tsx`), markdown/math renderers, and rarely opened drawers with `React.lazy` + `Suspense` or dynamic `import()`.

```tsx
const CodeEditor = lazy(() => import('./code-editor'))
```

### 2.3 Conditional Module Loading & Intent Preloading

- Load feature-gated assets (such as `zh-console.json`, chart engines, or QR/export helpers) only when the route or action is entered.
- Preload heavy route chunks on hover/focus (`onMouseEnter` / `onFocus` or TanStack Router `preload: 'intent'`) so navigation feels instantaneous without bloating initial load.

---

## 3. Client-Side Data & Events

### 3.1 Request Deduplication via TanStack Query

Use TanStack Query (`useQuery`, shared `queryKey`, sensible `staleTime`) as the single source of truth for server state. Do not duplicate server payloads into Zustand or trigger manual `useEffect` fetches when multiple components need the same endpoint.

### 3.2 Deduplicate Global Event Listeners & Use Passive Listeners

- Share a single module-level listener (ref-counted subscriber `Set`) when many mounted components observe `keydown`, `resize`, or `storage`.
- Pass `{ passive: true }` on `wheel` and `touchstart`/`touchmove` listeners that never call `preventDefault()`.

### 3.3 Version and Minimize `localStorage`

- Namespace keys under `adtyai:` with a version suffix when schema changes can break deserialization.
- Store only minimal UI preferences (theme, language, table density); never persist secrets, full API keys, or large query caches.
- Wrap `localStorage` reads/writes in `try/catch` for private-browsing/quota safety and cache frequent synchronous reads in memory.

---

## 4. Re-render Optimization

### 4.1 Derive State During Render

Compute derived values directly during render instead of syncing them via `useEffect` + `setState`.

```tsx
// Correct: zero extra render pass
const fullLabel = `${siteName} (${subdomain})`
```

### 4.2 Narrow Subscriptions & Effect Dependencies

- In Zustand, select primitive slices (`useStore((s) => s.sidebarOpen)`) rather than subscribing to the whole store object.
- Depend on primitive fields (`user.id`) in `useEffect` rather than unstable object references.
- Move user-triggered side effects into event handlers instead of watching state flips in `useEffect`.

### 4.3 Memoization Hygiene

- Do **not** wrap trivial primitive expressions (`a && b`, `count > 0`) in `useMemo`.
- Extract non-primitive default props (`const EMPTY_ITEMS: Item[] = []`) to module scope so `React.memo` children are not invalidated on every parent render.
- Hoist heavy subtrees into `React.memo` components only when profiling shows parent state changes trigger expensive child work.

### 4.4 State Updates, Transitions & Transient Refs

- Use functional updates `setItems((prev) => [...prev, item])` to keep callbacks stable without stale closures.
- Use lazy initializers `useState(() => parseInitialValue())` for expensive one-time computation.
- Use `useTransition` / `startTransition` for non-urgent filter/tab updates to keep typing responsive.
- Store high-frequency transient values (timers, scroll coordinates, previous focus) in `useRef` rather than `useState`.

---

## 5. Rendering Performance

### 5.1 Animate Wrapper Elements & Keep SVGs Lean

- Animate a wrapping `<div>` with GPU-composited `transform`/`opacity` instead of animating `<svg>` attributes directly.
- Keep inline SVG paths minimal and concise.

### 5.2 Virtualization & `content-visibility` for Long Lists

- Use `@tanstack/react-virtual` (or CSS `content-visibility: auto; contain-intrinsic-size: ...`) for long tables, logs, and model catalogs.
- Hoist static JSX elements outside render functions when they never depend on props or state.

### 5.3 Explicit Conditional Rendering & `<Activity>`

- Avoid `{count && <Badge />}` (renders `0` when falsy); use `{count > 0 ? <Badge /> : null}`.
- For tabs/drawers that preserve expensive internal state when hidden, consider React 19 `<Activity mode={visible ? 'visible' : 'hidden'}>` instead of unmounting/remounting.
- Prefer `useTransition`'s `isPending` over manual `isLoading` boolean toggling for transition-driven UI updates.

---

## 6. JavaScript Performance

### 6.1 Avoid Layout Thrashing

Batch DOM reads (`getBoundingClientRect`, `scrollHeight`) before DOM writes; prefer CSS classes over repeated inline style mutations inside loops.

### 6.2 Algorithmic & Loop Efficiency

- Build `Map` / `Set` indexes for repeated `O(1)` lookups instead of nested `.find()` / `.includes()` calls (`O(n²)`).
- Combine chained `.filter().map()` passes into a single loop on hot data arrays (large log tables, pricing lists).
- Check `a.length !== b.length` early before deep array comparisons; return early from functions once the outcome is known.
- Hoist constant `RegExp` instances to module scope (avoid stateful `/g` regex sharing without resetting `lastIndex`).
- Find min/max in a single linear loop instead of sorting the entire array.
- Use immutable `array.toSorted(...)` instead of mutating `array.sort(...)` on React props or query cache data.

---

## 7. Advanced Patterns

### 7.1 Initialize App Singletons Once

Guard one-time browser bootstrap work (event bridges, global listeners, third-party widget loaders) with a module-level flag rather than relying on component mount count (React StrictMode runs effects twice in dev).

### 7.2 Stable Event Callbacks (`useEffectEvent` / Ref Pattern)

When an effect (WebSocket, timer, global listener) needs to read the latest callback or state without tearing down and resubscribing on every render, use React 19 `useEffectEvent` (or a ref updated on render).

---

## References

- React 19 docs: https://react.dev
- TanStack Query docs: https://tanstack.com/query/latest
- TanStack Router docs: https://tanstack.com/router/latest
- Rsbuild docs: https://rsbuild.dev

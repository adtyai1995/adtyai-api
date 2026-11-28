# Official shadcn/ui Workflow Reference (ADTY AI SPA Profile)

Vendored from the upstream shadcn/ui skill and pruned for this repository's stack: **React 19 + Rsbuild 2 SPA (`rsc: false`) + Base UI (`style: "base-nova"`) + Tailwind CSS 4 + Lucide (`lucide-react`) + Bun** (`web/components.json`).

> **IMPORTANT:** Run all CLI commands from `web/` using `bunx --bun shadcn@latest`. Always check existing components in `web/src/components/` before installing or writing new UI.

## Principles

1. **Reuse repo components first.** Check `web/src/components/` and `web/src/components/ui/` before reaching for `shadcn search` or custom markup.
2. **Compose, don't reinvent.** Settings page = `SettingsSection` + `Tabs` + form controls. Data views = `ContentSection` + shared `DataTable`.
3. **Use built-in variants before custom styles.** `variant="outline"`, `size="sm"`, etc.
4. **Use semantic colors.** `bg-primary`, `text-muted-foreground` — never raw values like `bg-blue-500`.

## Critical Rules

### Styling & Tailwind → [styling.md](./rules/styling.md)

- **`className` for layout, not styling.** Never override component colors or typography.
- **No `space-x-*` or `space-y-*`.** Use `flex` with `gap-*` (`flex flex-col gap-*`).
- **Use `size-*` when width and height are equal.** `size-10` not `w-10 h-10`.
- **Use `truncate` shorthand.** Not `overflow-hidden text-ellipsis whitespace-nowrap`.
- **No manual `dark:` color overrides.** Use semantic tokens (`bg-background`, `text-muted-foreground`).
- **Use `cn()` for conditional classes.** Don't write manual template literal ternaries.
- **No manual `z-index` on overlay components.** `Dialog`, `Sheet`, `Popover`, etc. handle their own stacking.

### Forms & Inputs → [forms.md](./rules/forms.md)

- **Forms use `FieldGroup` + `Field`.** Never use raw `div` with `space-y-*` or `grid gap-*` for form layout.
- **`InputGroup` uses `InputGroupInput`/`InputGroupTextarea`.** Never raw `Input`/`Textarea` inside `InputGroup`.
- **Buttons inside inputs use `InputGroup` + `InputGroupAddon`.**
- **Option sets (2–7 choices) use `ToggleGroup`.** Don't loop `Button` with manual active state.
- **`FieldSet` + `FieldLegend` for grouping related checkboxes/radios.** Don't use a `div` with a heading.
- **Field validation uses `data-invalid` + `aria-invalid`.** `data-invalid` on `Field`, `aria-invalid` on the control. For disabled: `data-disabled` on `Field`, `disabled` on the control.

### Component Structure → [composition.md](./rules/composition.md)

- **Items always inside their Group.** `SelectItem` → `SelectGroup`. `DropdownMenuItem` → `DropdownMenuGroup`. `CommandItem` → `CommandGroup`.
- **Use Base UI `render` (never Radix `asChild`) for custom triggers.** Add `nativeButton={false}` when rendering a non-button element. → [base-vs-radix.md](./rules/base-vs-radix.md)
- **Dialog, Sheet, and Drawer always need a Title.** `DialogTitle`, `SheetTitle`, `DrawerTitle` required for accessibility. Use `className="sr-only"` if visually hidden.
- **Use full Card composition.** `CardHeader`/`CardTitle`/`CardDescription`/`CardContent`/`CardFooter`.
- **Button has no `isPending`/`isLoading`.** Compose with `Spinner` + `data-icon` + `disabled`.
- **`TabsTrigger` must be inside `TabsList`.** Never render triggers directly in `Tabs`.
- **`Avatar` always needs `AvatarFallback`.**

### Use Components, Not Custom Markup → [composition.md](./rules/composition.md)

- **Callouts use `Alert`.**
- **Empty states use `Empty`.**
- **Toast via `sonner`.**
- **Use `Separator`** instead of `<hr>` or `<div className="border-t">`.
- **Use `Skeleton`** for loading placeholders.
- **Use `Badge`** instead of custom styled spans.

### Icons → [icons.md](./rules/icons.md)

- **Icons in `Button` use `data-icon`.** `data-icon="inline-start"` or `data-icon="inline-end"` on the icon.
- **No sizing classes on icons inside components.** Components handle icon sizing via CSS.
- **Pass icons as objects, not string keys.** Match the repo's configured icon usage (`web/components.json` uses `lucide` / `lucide-react` imports).

## Key Project Config (`web/components.json`)

- **`style`**: `base-nova` (Base UI primitives; never emit Radix-only props)
- **`rsc`**: `false` (Rsbuild SPA; never add `"use client"` directives)
- **`tailwind`**: v4 (`src/styles/index.css` with `@theme inline`, no `tailwind.config.js`)
- **`aliases`**: `@/components`, `@/components/ui`, `@/lib`, `@/lib/utils`, `@/hooks`
- **`packageManager`**: `bun`

## Workflow

1. **Inspect repo first** — check `web/src/components/` and `web/src/components/ui/` (or run `cd web && bunx --bun shadcn@latest info --json`). Never re-add an already installed component.
2. **Preview before installing or updating** — use `--dry-run`, `--diff`, and `--view` instead of fetching raw files manually.
3. **Review added files** — verify aliases (`@/...`), Base UI `render` props, icons, AGPL copyright header, and [Critical Rules](#critical-rules).
4. **Never use `--overwrite`** without explicit user approval.

## Updating Components

```bash
cd web
bunx --bun shadcn@latest add button --dry-run
bunx --bun shadcn@latest add button --diff button.tsx
bunx --bun shadcn@latest add @acme/form --view button.tsx
```

1. Run `--dry-run` to list affected files.
2. Run `--diff <file>` for each file to inspect upstream vs local changes.
3. Merge local customizations carefully; never overwrite without approval.

## Detailed References

- [rules/forms.md](./rules/forms.md) — FieldGroup, Field, InputGroup, ToggleGroup, FieldSet, validation states
- [rules/composition.md](./rules/composition.md) — Groups, overlays, Card, Tabs, Avatar, Alert, Empty, Toast, Separator, Skeleton, Badge, Button loading
- [rules/icons.md](./rules/icons.md) — `data-icon`, icon sizing, passing icons as objects
- [rules/styling.md](./rules/styling.md) — Semantic colors, variants, `className`, spacing, `size-*`, `truncate`, `cn()`, z-index
- [rules/base-vs-radix.md](./rules/base-vs-radix.md) — Base UI `render`, `Select`, `ToggleGroup`, `Slider`, `Accordion`
- [cli.md](./cli.md) — CLI commands and flags
- [customization.md](./customization.md) — Tailwind v4 theming, CSS variables, extending components

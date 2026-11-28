# Customization & Theming (Tailwind CSS v4 + Base UI)

Components reference semantic CSS variable tokens defined in `web/src/styles/index.css` / `web/src/styles/theme.css`.

## Contents

- How it works (CSS variables → Tailwind v4 utilities → components)
- Color variables and OKLCH format
- Dark mode setup
- Adding custom colors (Tailwind v4 `@theme inline`)
- Border radius
- Customizing components (variants, `className`, Base UI wrappers)
- Checking for updates

---

## How It Works

1. CSS variables are defined in `:root` (light) and `.dark` (dark mode).
2. Tailwind CSS v4 maps them to utilities via `@theme inline`: `bg-primary`, `text-muted-foreground`, etc.
3. Components consume semantic utilities — changing a token updates all referencing components.

---

## Color Variables

Every color follows the `name` / `name-foreground` convention (base for backgrounds, `-foreground` for text/icons on that background):

| Variable | Purpose |
| --- | --- |
| `--background` / `--foreground` | Page background and default text |
| `--card` / `--card-foreground` | Card surfaces |
| `--primary` / `--primary-foreground` | Primary buttons and actions |
| `--secondary` / `--secondary-foreground` | Secondary actions |
| `--muted` / `--muted-foreground` | Muted/disabled states |
| `--accent` / `--accent-foreground` | Hover and accent states |
| `--destructive` / `--destructive-foreground` | Error and destructive actions |
| `--border` | Default border color |
| `--input` | Form input borders |
| `--ring` | Focus ring color |
| `--chart-1` through `--chart-5` | Chart/data visualization |
| `--sidebar-*` | Sidebar-specific colors |
| `--surface` / `--surface-foreground` | Secondary surface |

Colors use OKLCH: `--primary: oklch(0.553 0.221 260.8)` (lightness 0–1, chroma, hue 0–360). See root `DESIGN.md` for ADTY AI's exact palette tokens.

---

## Dark Mode

Class-based toggle via `.dark` on `document.documentElement`, managed by the SPA's theme store and boot script (`web/src/styles/`). Never add manual `dark:` color overrides on components; rely on semantic CSS tokens.

---

## Adding Custom Colors (Tailwind CSS v4)

Add variables to the existing global CSS file (`web/src/styles/index.css` / `theme.css`) and register them with `@theme inline`. Never create a separate CSS file or a `tailwind.config.js`.

```css
/* 1. Define in global CSS */
:root {
  --warning: oklch(0.84 0.16 84);
  --warning-foreground: oklch(0.28 0.07 46);
}
.dark {
  --warning: oklch(0.41 0.11 46);
  --warning-foreground: oklch(0.99 0.02 95);
}

/* 2. Register with Tailwind v4 */
@theme inline {
  --color-warning: var(--warning);
  --color-warning-foreground: var(--warning-foreground);
}
```

```tsx
// 3. Use in components
<div className="bg-warning text-warning-foreground">Warning</div>
```

---

## Border Radius

`--radius` controls border radius globally. Components derive sizes from it (`rounded-lg` = `var(--radius)`, `rounded-md` = `calc(var(--radius) - 2px)`).

---

## Customizing Components

See [rules/styling.md](./rules/styling.md) for Incorrect/Correct examples. Prefer in order:

1. **Built-in variants**: `<Button variant="outline" size="sm">Click</Button>`
2. **Layout `className` only**: `<Card className="mx-auto max-w-md">...</Card>`
3. **Add a `cva` variant** in the UI component source when genuinely reusable
4. **Wrapper components** using Base UI `render` composition (and reuse existing shared wrappers like `ConfirmDialog` in `web/src/components/` first!):

```tsx
<AlertDialog>
  <AlertDialogTrigger render={<Button variant="destructive" />}>
    Delete
  </AlertDialogTrigger>
  <AlertDialogContent>
    <AlertDialogHeader>
      <AlertDialogTitle>{title}</AlertDialogTitle>
      <AlertDialogDescription>{description}</AlertDialogDescription>
    </AlertDialogHeader>
    <AlertDialogFooter>
      <AlertDialogCancel>Cancel</AlertDialogCancel>
      <AlertDialogAction onClick={onConfirm}>Confirm</AlertDialogAction>
    </AlertDialogFooter>
  </AlertDialogContent>
</AlertDialog>
```

---

## Checking for Updates

Run from `web/`:

```bash
bunx --bun shadcn@latest add button --dry-run
bunx --bun shadcn@latest add button --diff button.tsx
```

See [official-shadcn-ui-workflow.md](./official-shadcn-ui-workflow.md#updating-components) for the smart merge workflow.

---
name: shadcn-ui
description: >-
  Give the assistant project-aware shadcn/ui context for this Rsbuild + Base UI
  + Tailwind CSS 4 SPA (`web/components.json`, style `base-nova`, `rsc: false`,
  `iconLibrary: lucide`). Use when working on web UI, shadcn components, or
  composition patterns.
---

# Skills (shadcn/ui — ADTY AI Base UI Profile)

This repository's frontend (`web/`) uses **React 19 + Rsbuild 2 + Base UI (`style: "base-nova"`) + Tailwind CSS 4 + Lucide (`lucide-react`)** with `rsc: false` and **Bun** as package manager (`web/components.json`).

> **Project Priority (mandatory):** Before installing or writing any UI component, search `web/src/components/` and the relevant feature directory first (see `AGENTS.md` and `web/AGENTS.md`). Reuse shared business components (`CopyButton`, `ConfirmDialog`, `ContentSection`, `SettingsSection`, etc.) before adding new primitives.

## Quick Commands

Run shadcn CLI from `web/` using Bun:

```bash
cd web && bunx --bun shadcn@latest info --json
```

## Reference Docs (Pruned for Base UI + Tailwind v4 SPA)

Vendored upstream guidance under [`vendor/shadcn/`](./vendor/shadcn/) has been trimmed to remove Radix-only, Next.js/RSC, and Tailwind v3 material:

| Doc | Path |
| --- | --- |
| Workflow reference | [`vendor/shadcn/official-shadcn-ui-workflow.md`](./vendor/shadcn/official-shadcn-ui-workflow.md) |
| CLI reference | [`vendor/shadcn/cli.md`](./vendor/shadcn/cli.md) |
| Theming / customization (Tailwind v4) | [`vendor/shadcn/customization.md`](./vendor/shadcn/customization.md) |
| MCP | [`vendor/shadcn/mcp.md`](./vendor/shadcn/mcp.md) |
| Forms | [`vendor/shadcn/rules/forms.md`](./vendor/shadcn/rules/forms.md) |
| Composition | [`vendor/shadcn/rules/composition.md`](./vendor/shadcn/rules/composition.md) |
| Icons | [`vendor/shadcn/rules/icons.md`](./vendor/shadcn/rules/icons.md) |
| Styling | [`vendor/shadcn/rules/styling.md`](./vendor/shadcn/rules/styling.md) |
| Base UI API rules | [`vendor/shadcn/rules/base-vs-radix.md`](./vendor/shadcn/rules/base-vs-radix.md) |

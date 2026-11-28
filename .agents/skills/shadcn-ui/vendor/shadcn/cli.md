# shadcn CLI Reference (ADTY AI SPA Profile)

Configuration is read from `web/components.json`. Always run CLI commands from `web/` with `bunx --bun shadcn@latest`. Only use the documented flags below — there is no `--package-manager` flag (detected from `bun.lock`).

## Commands

### `info` — Inspect project configuration

```bash
cd web && bunx --bun shadcn@latest info --json
```

Displays resolved aliases, `style` (`base-nova`), Tailwind v4 CSS path (`src/styles/index.css`), `iconLibrary`, and installed UI components.

### `add` — Add or preview components

> **IMPORTANT:** Always use `--dry-run`, `--diff`, or `--view` before writing changes. Never fetch raw component files from GitHub manually.

```bash
cd web && bunx --bun shadcn@latest add [components...] [options]
```

| Flag | Short | Description | Default |
| --- | --- | --- | --- |
| `--yes` | `-y` | Skip confirmation prompt | `false` |
| `--overwrite` | `-o` | Overwrite existing files (requires user approval) | `false` |
| `--cwd <cwd>` | `-c` | Working directory | current |
| `--path <path>` | `-p` | Target path for the component | — |
| `--silent` | `-s` | Mute output | `false` |
| `--dry-run` | | Preview all changes without writing files | `false` |
| `--diff [path]` | | Show diffs (implies `--dry-run`) | — |
| `--view [path]` | | Show file contents (implies `--dry-run`) | — |

```bash
bunx --bun shadcn@latest add button --dry-run
bunx --bun shadcn@latest add button --diff button.tsx
bunx --bun shadcn@latest add button --view button.tsx
```

### `search` — Search registries

```bash
cd web && bunx --bun shadcn@latest search @shadcn -q "sidebar"
```

Flags: `--query` (`-q`), `--limit` (`-l`, default `100`), `--offset` (`-o`, default `0`), `--cwd` (`-c`).

### `view` — Browse registry item details

```bash
cd web && bunx --bun shadcn@latest view @shadcn/button
```

Prefer `add --dry-run/--diff/--view` when previewing changes against this project's resolved paths and CSS.

### `docs` — Get component documentation URLs

```bash
cd web && bunx --bun shadcn@latest docs button dialog select
```

Returns resolved Base UI docs, examples, and API reference URLs for the requested components.

### `diff` (Deprecated)

Do not use `shadcn diff`; use `bunx --bun shadcn@latest add <component> --diff` instead.

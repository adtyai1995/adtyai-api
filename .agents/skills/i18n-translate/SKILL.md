---
name: i18n-translate
description: >-
  Complete and maintain frontend i18n translations for this project. Covers
  finding missing translation keys, detecting untranslated entries, and adding
  translations across the two formal locales (`en.json`, public `zh.json`, and
  lazy `zh-console.json`). Use for any task involving frontend locale files,
  missing translation keys, untranslated UI text, `t(...)` keys,
  `useTranslation()`, static i18n keys, button/label/toast/dialog/placeholder/
  validation copy, or adding/fixing even a single i18n key. Always load and
  follow this skill before translating, adding locale keys, or editing frontend
  i18n files.
---

# Frontend i18n Translation Workflow

## Formal Languages & Split Chinese Bundle Architecture

The formal product languages are **Simplified Chinese (`zh` / `zh-CN`)** and **English (`en`)** only.
Chinese translations are split across two **disjoint** files enforced by `web/scripts/adty/i18n-check.mjs`:

| File | Role | Constraints |
| --- | --- | --- |
| `web/src/i18n/locales/en.json` | Base English source strings | Flat JSON under `"translation"` |
| `web/src/i18n/locales/zh.json` | Public / landing / auth / shared UI strings | Must stay **<= 80 KiB minified** (`PUBLIC_ZH_MAX_MINIFIED_BYTES = 80 * 1024`) |
| `web/src/i18n/locales/zh-console.json` | Authenticated console / admin / site-owner / staff strings (lazy-loaded) | Must be **strictly disjoint** from `zh.json`; `zh.json ∪ zh-console.json` must equal `en.json` |

- **Where new Chinese keys go**:
  - Put strings rendered on unauthenticated / public pages (landing home, login/register/reset, public `/pricing`, `/affiliate`, `/partner`, legal pages, shared shell errors) in **`zh.json`**.
  - Put all authenticated console, wallet, logs, tickets, team, site-owner, staff, and admin strings in **`zh-console.json`** so `zh.json` stays well under the 80 KiB minified budget.
  - Never place the same key in both `zh.json` and `zh-console.json` — `i18n-check.mjs` fails immediately on duplicates.
- `zh-TW`, `fr`, `ja`, `ko`, `ru`, and `vi` locale packs were removed. Do **not** restore them, generate scripts targeting them, or add them to the language selector.
- `bun run i18n:sync` must not be committed when it reorders or rewrites keys outside the current change. Insert only the new keys and keep surrounding entries untouched.
- Never translate the product brand name `ADTY AI`.

## Mandatory Preflight

- Read this entire `SKILL.md` before any frontend i18n work, including one-key fixes.
- Confirm the source text comes from a `t(...)` key, `en.json`, existing UI copy, or an explicitly requested new UI string.
- Use the user conversation only to understand the task target. Do not copy chat wording or review notes directly into locale values.
- Before translating each key, re-think the intended UI copy from the code and locale context, and decide whether the Chinese entry belongs in public `zh.json` or console `zh-console.json`.

### Hard Constraint: Locale Writes Go Through the Script

- You MUST NOT edit `web/src/i18n/locales/*.json` directly with text-editing tools (search-and-replace, manual JSON edits, etc.), even for a single key.
- ALL locale writes MUST go through a temporary `add-missing-keys.mjs` script (writing `en.json`, `zh.json`, and `zh-console.json` atomically with alphabetical sorting and disjointness + 80 KiB budget verification), followed by `node scripts/adty/i18n-check.mjs` (from `web/`).
- The script does not invent translations for you — populate its `newKeys` object with carefully crafted `en`, `zh` (public), and `zhConsole` (console) copy first.

## Scope Checklist

Treat a task as covered by this skill if it involves:

- `i18n`, translation, locale files, language packs, missing keys, or untranslated text
- `t('...')`, `useTranslation()`, `static-keys.ts`, or `web/src/i18n/locales/{en,zh,zh-console}.json`
- UI copy in buttons, labels, toasts, dialogs, placeholders, validation messages, descriptions, or empty states
- Review findings about missing i18n keys or `zh.json` size budget

## Overview

- Locale files: `web/src/i18n/locales/en.json`, `web/src/i18n/locales/zh.json`, and `web/src/i18n/locales/zh-console.json`
- Format: flat JSON with only the single top-level `"translation"` key; keys are English source strings
- Interface language codes (`web/src/i18n/languages.ts`): `en` and `zhCN` (content keys: `en` and `zh-CN`)
- Verification script: `cd web && node scripts/adty/i18n-check.mjs`
- Sync report script: `cd web && bun run i18n:sync` (inspect only; never commit unrelated key reorders)

## Small Fix Path

For a single known missing key (still script-only, no direct JSON edits):

1. Confirm the exact key at the call site and check whether it is absent from `en.json` and both `zh.json` / `zh-console.json`.
2. Decide whether the key belongs in `zh` (public) or `zhConsole` (authenticated console — default for most console features).
3. Add the key via a temporary `web/scripts/add-missing-keys.mjs` populating `en` and either `zh` or `zhConsole`.
4. Run `cd web && node scripts/add-missing-keys.mjs && node scripts/adty/i18n-check.mjs`.
5. Delete the temporary script after verification.

## Workflow

### Step 1: Check existing keys & size budget

```bash
cd web && node scripts/adty/i18n-check.mjs
```

### Step 2: Find missing keys (used in code but not in `en.json`)

Create and run a temporary `web/scripts/find-missing-keys.mjs`:

```javascript
import fs from 'node:fs/promises'
import path from 'node:path'

const LOCALES_DIR = path.resolve('src/i18n/locales')
const SRC_DIR = path.resolve('src')

const en = JSON.parse(await fs.readFile(path.join(LOCALES_DIR, 'en.json'), 'utf8'))
const enKeys = new Set(Object.keys(en.translation))

const tCallRegex = /\bt\(\s*['"`]([^'"`\n]+?)['"`]\s*[,)]/g
const tCallMultilineRegex = /\bt\(\s*['"`]([^'"`]+?)['"`]\s*\)/g

async function walkDir(dir) {
  const files = []
  const entries = await fs.readdir(dir, { withFileTypes: true })
  for (const entry of entries) {
    const fullPath = path.join(dir, entry.name)
    if (entry.isDirectory()) {
      if (['node_modules', '.git', 'locales', '_reports', '_extras'].includes(entry.name)) continue
      files.push(...(await walkDir(fullPath)))
    } else if (/\.(tsx?|jsx?)$/.test(entry.name)) {
      files.push(fullPath)
    }
  }
  return files
}

const files = await walkDir(SRC_DIR)
const missingKeys = new Map()

for (const file of files) {
  const content = await fs.readFile(file, 'utf8')
  const relPath = path.relative(SRC_DIR, file)
  for (const regex of [tCallRegex, tCallMultilineRegex]) {
    regex.lastIndex = 0
    let match
    while ((match = regex.exec(content)) !== null) {
      const key = match[1]
      if (key.startsWith('{{') || key.includes('${')) continue
      if (!enKeys.has(key)) {
        if (!missingKeys.has(key)) missingKeys.set(key, [])
        missingKeys.get(key).push(relPath)
      }
    }
  }
}

if (missingKeys.size === 0) {
  console.log('All t() keys found in en.json!')
} else {
  console.log(`Found ${missingKeys.size} missing keys:\n`)
  for (const [key, files] of [...missingKeys.entries()].sort(([a], [b]) => a.localeCompare(b))) {
    console.log(`  "${key}"`)
    for (const f of [...new Set(files)]) console.log(`    -> ${f}`)
  }
}
```

### Step 3: Find untranslated entries across both `zh.json` and `zh-console.json`

Create and run a temporary `web/scripts/find-untranslated.mjs`:

```javascript
import fs from 'node:fs/promises'
import path from 'node:path'

const LOCALES_DIR = path.resolve('src/i18n/locales')
const en = JSON.parse(await fs.readFile(path.join(LOCALES_DIR, 'en.json'), 'utf8'))
const zhPublic = JSON.parse(await fs.readFile(path.join(LOCALES_DIR, 'zh.json'), 'utf8'))
const zhConsole = JSON.parse(await fs.readFile(path.join(LOCALES_DIR, 'zh-console.json'), 'utf8'))
const enTrans = en.translation

const skipPatterns = [
  /^https?:\/\//, /^smtp\./, /^socks5:/, /^name@/, /^noreply@/,
  /^org-/, /^gpt-/, /^claude-/, /^gemini-/, /^\[?\{/,
  /^\/your\//, /^example\./, /^AZURE_/, /^AccessKey/,
  /^Client /, /^Webhook URL/, /^API URL$/, /^Well-Known/, /^Quota:$/,
]

const brandNames = new Set([
  'ADTY AI', 'Anthropic', 'BEpusdt', 'Claude', 'Cloudflare', 'DeepSeek',
  'Epay', 'Gemini', 'Midjourney', 'MiniMax', 'Mistral', 'Moonshot',
  'Ollama', 'OpenAI', 'OpenRouter', 'Perplexity', 'Replicate', 'Resend',
  'SiliconFlow', 'Telegram', 'Tencent', 'Turnstile', 'Vertex AI',
  'VolcEngine', 'X Layer',
])

for (const [packName, trans] of [
  ['zh.json (public)', zhPublic.translation],
  ['zh-console.json (console)', zhConsole.translation],
]) {
  const untranslated = {}
  for (const [key, locVal] of Object.entries(trans)) {
    const enVal = enTrans[key]
    if (enVal === undefined || locVal !== enVal) continue
    if (brandNames.has(key)) continue
    if (skipPatterns.some((p) => p.test(key))) continue
    if (typeof enVal === 'string' && enVal.length < 4) continue
    if (/[a-zA-Z]{3,}/.test(String(enVal))) untranslated[key] = enVal
  }
  const count = Object.keys(untranslated).length
  console.log(`\n=== ${packName}: ${count} untranslated ===`)
  for (const [k, v] of Object.entries(untranslated)) {
    console.log(`  ${JSON.stringify(k)}: ${JSON.stringify(v)}`)
  }
}
```

### Step 4: Add translations (`en.json`, `zh.json`, and `zh-console.json`)

This script is the ONLY sanctioned way to write locale values. Create a temporary `web/scripts/add-missing-keys.mjs`:

```javascript
import fs from 'node:fs/promises'
import path from 'node:path'

const LOCALES_DIR = path.resolve('src/i18n/locales')
const PUBLIC_ZH_BUDGET_BYTES = 80 * 1024

function stableStringify(obj) {
  return JSON.stringify(obj, null, 2) + '\n'
}

// Put public/landing/auth keys in `zh` (must keep zh.json <= 80 KiB minified).
// Put authenticated console/admin/site-owner/staff keys in `zhConsole`.
// Never put the same key in both `zh` and `zhConsole`.
const newKeys = {
  en: { /* "key": "English value" */ },
  zh: { /* "public-key": "公开页简体中文翻译" */ },
  zhConsole: { /* "console-key": "控制台简体中文翻译" */ },
}

async function readLocale(name) {
  return JSON.parse(await fs.readFile(path.join(LOCALES_DIR, `${name}.json`), 'utf8'))
}

async function writeLocale(name, json) {
  json.translation = Object.fromEntries(
    Object.entries(json.translation).sort(([a], [b]) => a.localeCompare(b))
  )
  await fs.writeFile(path.join(LOCALES_DIR, `${name}.json`), stableStringify(json), 'utf8')
}

async function main() {
  for (const key of Object.keys(newKeys.zh)) {
    if (Object.hasOwn(newKeys.zhConsole, key)) {
      throw new Error(`Duplicate key in both newKeys.zh and newKeys.zhConsole: ${key}`)
    }
  }

  const enJson = await readLocale('en')
  const zhJson = await readLocale('zh')
  const zhConsoleJson = await readLocale('zh-console')

  let enCount = 0
  for (const [key, value] of Object.entries(newKeys.en)) {
    if (enJson.translation[key] !== value) {
      enJson.translation[key] = value
      enCount++
    }
  }

  let zhPublicCount = 0
  for (const [key, value] of Object.entries(newKeys.zh)) {
    if (Object.hasOwn(zhConsoleJson.translation, key)) {
      delete zhConsoleJson.translation[key]
    }
    if (zhJson.translation[key] !== value) {
      zhJson.translation[key] = value
      zhPublicCount++
    }
  }

  let zhConsoleCount = 0
  for (const [key, value] of Object.entries(newKeys.zhConsole)) {
    if (Object.hasOwn(zhJson.translation, key)) {
      // Keep existing public placement unless explicitly migrating.
      throw new Error(`Key already exists in zh.json (public): ${key}. Update newKeys.zh instead.`)
    }
    if (zhConsoleJson.translation[key] !== value) {
      zhConsoleJson.translation[key] = value
      zhConsoleCount++
    }
  }

  const zhPublicBytes = Buffer.byteLength(JSON.stringify({ translation: zhJson.translation }), 'utf8')
  if (zhPublicBytes > PUBLIC_ZH_BUDGET_BYTES) {
    throw new Error(`zh.json minified size (${zhPublicBytes} B) exceeds 80 KiB budget; move console keys to zh-console.json`)
  }

  if (enCount > 0) await writeLocale('en', enJson)
  if (zhPublicCount > 0 || zhConsoleCount > 0) {
    await writeLocale('zh', zhJson)
    await writeLocale('zh-console', zhConsoleJson)
  }

  console.log(
    `Applied: en=${enCount}, zh(public)=${zhPublicCount} (${(zhPublicBytes / 1024).toFixed(1)} KiB), zh-console=${zhConsoleCount}`
  )
}

main().catch((err) => { console.error(err); process.exitCode = 1 })
```

### Step 5: Verify and clean up

```bash
cd web
node scripts/add-missing-keys.mjs   # apply translations to en.json + zh.json / zh-console.json
node scripts/adty/i18n-check.mjs    # verify disjointness, completeness, and <= 80 KiB zh.json budget
node scripts/find-missing-keys.mjs  # optional: verify no missing t() keys
```

Delete all temporary scripts (`add-missing-keys.mjs`, `find-missing-keys.mjs`, `find-untranslated.mjs`) after completion.

## Translation Guidelines

### Source Text Rules

- Reconsider every key's UI meaning before translating: component location, user action, placeholders, and whether the copy is a noun, command, status, or full sentence.
- Prefer the English key or `en` value as the source text. Use the call site to clarify meaning, tone, and layout constraints.
- Use sentence case for English UI copy and concise, natural Simplified Chinese for `zh` / `zh-console`.
- Preserve all `{{variable}}` interpolation placeholders verbatim in both languages.

| Language | File(s) | Notes |
| --- | --- | --- |
| English | `en.json` | Base locale, key = value |
| Simplified Chinese (public) | `zh.json` | Landing, auth, public pages; must remain <= 80 KiB minified |
| Simplified Chinese (console) | `zh-console.json` | Lazy-loaded console/admin/owner/staff keys; strictly disjoint from `zh.json` |

**Keep as English (do not translate):**

- Product & provider brand names (`ADTY AI`, `OpenAI`, `Claude`, `Gemini`, `BEpusdt`, `Resend`, `Cloudflare`, `Telegram`, `X Layer`, etc.)
- URLs, domain placeholders, and email placeholders
- Technical identifiers (JSON keys, API paths, HTTP status/error codes, model IDs)

**Always translate:**

- UI labels, button text, error messages, tooltips, empty states, and descriptions
- Time units (hours, minutes, days, months, years)
- Action words (Create, Edit, Freeze, Release, Void, Delete, etc.)

## Key Rules

1. Run all scripts from `web/`.
2. Use `node scripts/xxx.mjs` (ESM format).
3. Sort keys alphabetically when writing `en.json`, `zh.json`, and `zh-console.json`.
4. Keep `zh.json` and `zh-console.json` strictly disjoint and keep `zh.json` <= 80 KiB minified.
5. Never create or edit removed locale files (`zh-TW`, `fr`, `ja`, `ko`, `ru`, `vi`).
6. Never commit an `i18n:sync` reorder of unrelated keys.
7. Delete temporary scripts after completion.
8. Preserve every `{{variable}}` placeholder across `en.json` and `zh.json` / `zh-console.json`.
9. NEVER edit `locales/*.json` directly with text-editing tools; always use the script.

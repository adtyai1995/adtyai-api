---
name: i18n-translate
description: >-
  Complete and maintain frontend i18n translations for this project. Covers
  finding missing translation keys, detecting untranslated entries, and adding
  translations for the two formal locales (en and zh). Use for any task
  involving frontend locale files, missing translation keys, untranslated UI
  text, `t(...)` keys, `useTranslation()`, static i18n keys, button/label/
  toast/dialog/placeholder/validation copy, or adding/fixing even a single
  i18n key. Always load and follow this skill before translating, adding
  locale keys, or editing frontend i18n files.
---

# Frontend i18n Translation Workflow

## Formal Languages

The formal product languages are **Simplified Chinese (`zh` / `zh-CN`)** and **English (`en`)** only. A new user-facing string is not done until both `web/src/i18n/locales/en.json` and `web/src/i18n/locales/zh.json` contain it.

- `zh-TW`, `fr`, `ja`, `ko`, `ru`, and `vi` locale packs were removed and are listed in `docs/adty/deleted-paths.txt`. Do **not** restore them, generate scripts targeting them, or add them to the language selector.
- `bun run i18n:sync` must not be committed when it reorders or rewrites keys outside the current change. Insert only the new keys and keep surrounding entries untouched.
- Never translate the product brand name `ADTY AI`.

## Mandatory Preflight

- Read this entire `SKILL.md` before any frontend i18n work, including one-key fixes.
- Confirm the source text comes from a `t(...)` key, `en.json`, existing UI copy, or an explicitly requested new UI string.
- Use the user conversation only to understand the task target. Do not copy chat wording or review notes directly into locale values.
- Before translating each key, re-think the intended UI copy from the code and locale context.

### Hard Constraint: Locale Writes Go Through the Script

- You MUST NOT edit `web/src/i18n/locales/*.json` directly with text-editing tools (search-and-replace, manual JSON edits, etc.), even for a single key.
- ALL locale writes MUST go through a temporary `add-missing-keys.mjs` script (writing `en.json` and `zh.json` atomically with consistent alphabetical sorting), followed by `node scripts/adty/i18n-check.mjs` (from `web/`).
- The script does not invent translations for you — populate its `newKeys` object with carefully crafted `en` and `zh` copy first.

## Scope Checklist

Treat a task as covered by this skill if it involves:

- `i18n`, translation, locale files, language packs, missing keys, or untranslated text
- `t('...')`, `useTranslation()`, `static-keys.ts`, or `web/src/i18n/locales/{en,zh}.json`
- UI copy in buttons, labels, toasts, dialogs, placeholders, validation messages, descriptions, or empty states
- Review findings about missing i18n keys

## Overview

- Locale files: `web/src/i18n/locales/en.json` and `web/src/i18n/locales/zh.json`
- Format: flat JSON under `"translation"` key; keys are English source strings
- Base locale: `en.json`, fallback / Chinese locale: `zh.json`
- Interface language codes (`web/src/i18n/languages.ts`): `en` and `zhCN` (content keys: `en` and `zh-CN`)
- Verification script: `cd web && node scripts/adty/i18n-check.mjs`
- Sync report script: `cd web && bun run i18n:sync` (inspect only; never commit unrelated key reorders)

## Small Fix Path

For a single known missing key (still script-only, no direct JSON edits):

1. Confirm the exact key at the call site and verify whether it is absent from `en.json` / `zh.json`.
2. Add the key via a temporary `web/scripts/add-missing-keys.mjs` populating `en` and `zh`.
3. Run `cd web && node scripts/add-missing-keys.mjs && node scripts/adty/i18n-check.mjs`.
4. Delete the temporary script after verification.
5. Optionally run `bun run i18n:sync` only to inspect `_sync-report.json`; restore any unrelated reordered diff before committing.

## Workflow

### Step 1: Check existing keys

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

### Step 3: Find untranslated entries in `zh.json` (value equals English)

Create and run a temporary `web/scripts/find-untranslated.mjs`:

```javascript
import fs from 'node:fs/promises'
import path from 'node:path'

const LOCALES_DIR = path.resolve('src/i18n/locales')
const en = JSON.parse(await fs.readFile(path.join(LOCALES_DIR, 'en.json'), 'utf8'))
const zh = JSON.parse(await fs.readFile(path.join(LOCALES_DIR, 'zh.json'), 'utf8'))
const enTrans = en.translation
const zhTrans = zh.translation

// Brand names, URLs, and technical identifiers — skip these
const skipPatterns = [
  /^https?:\/\//, /^smtp\./, /^socks5:/, /^name@/, /^noreply@/,
  /^org-/, /^gpt-/, /^claude-/, /^gemini-/, /^\[?\{/,
  /^\/your\//, /^example\./, /^AZURE_/, /^AccessKey/,
  /^Client /, /^Webhook URL/, /^API URL$/, /^Well-Known/, /^Quota:$/,
]

const brandNames = new Set([
  'ADTY AI', 'Anthropic', 'BEpusdt', 'Claude', 'Cloudflare', 'Cohere',
  'DeepSeek', 'Epay', 'Gemini', 'Midjourney', 'MiniMax', 'Mistral',
  'Moonshot', 'Ollama', 'OpenAI', 'OpenRouter', 'Perplexity', 'Replicate',
  'Resend', 'SiliconFlow', 'Telegram', 'Tencent', 'Turnstile', 'Vertex AI',
  'VolcEngine', 'X Layer',
])

const untranslated = {}
for (const [key, enVal] of Object.entries(enTrans)) {
  const locVal = zhTrans[key]
  if (locVal === undefined || locVal !== enVal) continue
  if (brandNames.has(key)) continue
  if (skipPatterns.some((p) => p.test(key))) continue
  if (typeof enVal === 'string' && enVal.length < 4) continue
  if (/[a-zA-Z]{3,}/.test(String(enVal))) untranslated[key] = enVal
}

const count = Object.keys(untranslated).length
if (count > 0) {
  console.log(`\n=== zh (${count} untranslated) ===`)
  for (const [k, v] of Object.entries(untranslated)) {
    console.log(`  ${JSON.stringify(k)}: ${JSON.stringify(v)}`)
  }
} else {
  console.log('\n=== zh: all translated ===')
}
```

### Step 4: Add translations (`en` and `zh` only)

This script is the ONLY sanctioned way to write locale values. Create a temporary `web/scripts/add-missing-keys.mjs`:

```javascript
import fs from 'node:fs/promises'
import path from 'node:path'

const LOCALES_DIR = path.resolve('src/i18n/locales')

function stableStringify(obj) {
  return JSON.stringify(obj, null, 2) + '\n'
}

const newKeys = {
  en: { /* "key": "English value" */ },
  zh: { /* "key": "简体中文翻译" */ },
}

async function main() {
  let totalAdded = 0

  for (const [locale, trans] of Object.entries(newKeys)) {
    const filePath = path.join(LOCALES_DIR, `${locale}.json`)
    const json = JSON.parse(await fs.readFile(filePath, 'utf8'))

    let count = 0
    for (const [key, value] of Object.entries(trans)) {
      if (!Object.prototype.hasOwnProperty.call(json.translation, key) || json.translation[key] !== value) {
        json.translation[key] = value
        count++
      }
    }

    if (count > 0) {
      json.translation = Object.fromEntries(
        Object.entries(json.translation).sort(([a], [b]) => a.localeCompare(b))
      )
      await fs.writeFile(filePath, stableStringify(json), 'utf8')
    }

    console.log(`${locale}: ${count} translations applied`)
    totalAdded += count
  }

  console.log(`\nTotal: ${totalAdded} translations applied`)
}

main().catch((err) => { console.error(err); process.exitCode = 1 })
```

### Step 5: Verify and clean up

```bash
cd web
node scripts/add-missing-keys.mjs   # apply translations to en.json and zh.json
node scripts/adty/i18n-check.mjs    # verify formal keys exist in both locales
node scripts/find-missing-keys.mjs  # optional: verify no missing t() keys
```

Delete all temporary scripts (`add-missing-keys.mjs`, `find-missing-keys.mjs`, `find-untranslated.mjs`) after completion.

## Translation Guidelines

### Source Text Rules

- Reconsider every key's UI meaning before translating: component location, user action, placeholders, and whether the copy is a noun, command, status, or full sentence.
- Prefer the English key or `en` value as the source text. Use the call site to clarify meaning, tone, and layout constraints.
- Use sentence case for English UI copy and concise, natural Simplified Chinese for `zh`.
- Preserve all `{{variable}}` interpolation placeholders verbatim in both languages.

| Language | Code | Notes |
| --- | --- | --- |
| English | `en` | Base locale (`en.json`), key = value |
| Simplified Chinese | `zh` | Formal Chinese locale (`zh.json`), must be complete |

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
3. Sort keys alphabetically when writing `en.json` and `zh.json`.
4. Never create or edit removed locale files (`zh-TW`, `fr`, `ja`, `ko`, `ru`, `vi`).
5. Never commit an `i18n:sync` reorder of unrelated keys.
6. Delete temporary scripts after completion.
7. Preserve every `{{variable}}` placeholder in both `en.json` and `zh.json`.
8. NEVER edit `locales/*.json` directly with text-editing tools; always use the script.

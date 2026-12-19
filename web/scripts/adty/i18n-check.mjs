/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
// ADTY i18n integrity check:
//
//   node scripts/adty/i18n-check.mjs
//
// Verifies:
// 1. `en.json`, public `zh.json`, and lazy `zh-console.json` only contain the
//    top-level "translation" object.
// 2. `zh.json` and `zh-console.json` are disjoint and their union matches the
//    exact key set of `en.json`.
// 3. Every key has non-empty English (0 CJK) and Simplified Chinese text,
//    matching `{{placeholder}}` sets, and no translatable prose is left
//    untranslated in Chinese.
// 4. The public `zh.json` payload stays within the 80 KiB minified budget.
// 5. Every static `t(...)`, `i18nKey`, `*Key`, tracked dynamic label map in
//    `web/src/**`, and Go backend `common.NewMessage` / `ApiErrorT` /
//    `ApiSuccessT` / `message_key` / authz label key exists in `en.json`.
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative, resolve } from 'node:path'

import { BRAND_AND_LITERAL_KEYS, isLikelyUntranslated } from '../sync-i18n.mjs'
import {
  extractBlock,
  placeholderSignature,
  readStringExpr,
  readStringOrTernaryExpr,
  stripComments,
} from './i18n-check-lib.mjs'

const webDir = resolve(import.meta.dirname, '../..')
const repoRoot = resolve(webDir, '..')
const webSrcDir = resolve(webDir, 'src')
const localesDir = resolve(webDir, 'src/i18n/locales')
const PUBLIC_ZH_MAX_MINIFIED_BYTES = 80 * 1024

// Brand, network, protocol, and technical names intentionally kept verbatim.
const ADTY_LITERAL_KEYS = [
  'ADTY AI',
  'AZURE_OPENAI_ENDPOINT',
  'USDT',
  'Base URL',
  'Doubao',
  'HTTP/1.1',
  'OpenAI Responses',
  'Anthropic Messages',
  'Responses WebSocket',
  'SGLang',
  'SSL/TLS',
  'STARTTLS',
  'CC Switch',
  'USDT · TRC20',
  'USDT · ERC20',
  'USDT · BEP20',
  'USDT · Polygon',
  'USDT · X Layer',
  'BEpusdt',
  'USDT (BEpusdt)',
  '{{amount}} → {{net}} USDT',
  'token (unit)',
  'UTC',
  '{{method}} {{route}}',
]

const LITERAL_KEYS = new Set([...BRAND_AND_LITERAL_KEYS, ...ADTY_LITERAL_KEYS])

function readTranslations(name) {
  const file = resolve(localesDir, `${name}.json`)
  const parsed = JSON.parse(readFileSync(file, 'utf8'))
  if (
    !parsed ||
    typeof parsed !== 'object' ||
    Array.isArray(parsed) ||
    Object.keys(parsed).length !== 1 ||
    !Object.hasOwn(parsed, 'translation') ||
    !parsed.translation ||
    typeof parsed.translation !== 'object' ||
    Array.isArray(parsed.translation)
  ) {
    const extraKeys =
      parsed && typeof parsed === 'object' && !Array.isArray(parsed)
        ? Object.keys(parsed).filter((k) => k !== 'translation')
        : []
    console.error(
      `i18n-check: ${name}.json must contain only the top-level "translation" object${
        extraKeys.length > 0
          ? ` (unexpected top-level keys: ${extraKeys.join(', ')})`
          : ''
      }`
    )
    process.exit(1)
  }
  return parsed.translation
}

function walkFiles(dir, filterFn, acc = []) {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    const st = statSync(full)
    if (st.isDirectory()) {
      if (
        name === 'node_modules' ||
        name === '__tests__' ||
        name === 'locales' ||
        name === 'dist'
      ) {
        continue
      }
      walkFiles(full, filterFn, acc)
    } else if (filterFn(full, name)) {
      acc.push(full)
    }
  }
  return acc
}

const english = readTranslations('en')
const zhPublic = readTranslations('zh')
const zhConsole = readTranslations('zh-console')

const problems = []

// 1. Ensure zh.json and zh-console.json do not duplicate keys.
for (const key of Object.keys(zhConsole)) {
  if (Object.hasOwn(zhPublic, key)) {
    problems.push(
      `zh-console: duplicate key already in zh.json ${JSON.stringify(key)}`
    )
  }
}

const zhCombined = { ...zhPublic, ...zhConsole }
const allKeys = [
  ...new Set([...Object.keys(english), ...Object.keys(zhCombined)]),
]

// 2. Check completeness, CJK-in-en, placeholder parity, and translation quality.
for (const key of allKeys) {
  const enValue = english[key]
  const zhValue = zhCombined[key]
  if (typeof enValue !== 'string' || enValue.trim() === '') {
    problems.push(`en: missing ${JSON.stringify(key)}`)
  } else if (/[\u4e00-\u9fff]/.test(enValue)) {
    problems.push(`en: contains CJK characters ${JSON.stringify(key)}`)
  }
  if (typeof zhValue !== 'string' || zhValue.trim() === '') {
    problems.push(`zh: missing ${JSON.stringify(key)}`)
    continue
  }
  if (
    typeof enValue === 'string' &&
    placeholderSignature(enValue) !== placeholderSignature(zhValue)
  ) {
    problems.push(
      `zh: placeholder mismatch for ${JSON.stringify(key)} (en=${placeholderSignature(enValue)} vs zh=${placeholderSignature(zhValue)})`
    )
  }
  if (
    typeof enValue === 'string' &&
    !LITERAL_KEYS.has(key) &&
    isLikelyUntranslated({ locale: 'zh', baseValue: enValue, value: zhValue })
  ) {
    problems.push(`zh: same as English ${JSON.stringify(key)}`)
  }
}

// 3. Guard the public zh.json bundle size budget (< 80 KiB minified).
const zhPublicMinBytes = Buffer.byteLength(
  JSON.stringify({ translation: zhPublic }),
  'utf8'
)
if (zhPublicMinBytes > PUBLIC_ZH_MAX_MINIFIED_BYTES) {
  problems.push(
    `zh.json public pack is ${zhPublicMinBytes} bytes minified (budget: ${PUBLIC_ZH_MAX_MINIFIED_BYTES} bytes)`
  )
}

// 4. Scan web/src/** and Go backend for missing translation keys.
const referencedKeys = new Map() // key -> Set<relPath>
function recordRef(key, loc) {
  if (!key || typeof key !== 'string') return
  if (/^[\d.\-_/\\]+$/.test(key)) return
  if (
    key.startsWith('/api/') ||
    key.startsWith('http://') ||
    key.startsWith('https://')
  ) {
    return
  }
  if (!referencedKeys.has(key)) referencedKeys.set(key, new Set())
  referencedKeys.get(key).add(loc)
}

const tsFiles = walkFiles(webSrcDir, (_full, name) => {
  if (!/\.(ts|tsx)$/.test(name)) return false
  if (/\.test\.(ts|tsx)$/.test(name)) return false
  if (name.endsWith('.d.ts')) return false
  return true
})

const tCallRe = /(?:^|[^A-Za-z0-9_$.])(?:(?:i18n|i18next)\.)?t\s*\(/g
const i18nKeyAttrRe = /\bi18nKey\s*=\s*(?:\{\s*)?(?=['"`])/g
const propKeyRe =
  /\b(?:labelKey|titleKey|descriptionKey|descKey|messageKey|namedKey|floorKey|subtitleKey|placeholderKey|hintKey|emptyKey|actionKey|tooltipKey|headingKey|badgeKey|summaryKey|statusKey|reasonKey|nameKey)\s*:\s*(?=['"`])/g

for (const file of tsFiles) {
  const rel = relative(repoRoot, file).replaceAll('\\', '/')
  const cleaned = stripComments(readFileSync(file, 'utf8'), false)
  let m
  tCallRe.lastIndex = 0
  while ((m = tCallRe.exec(cleaned)) !== null) {
    for (const val of readStringOrTernaryExpr(cleaned, m.index + m[0].length)) {
      recordRef(val, rel)
    }
  }
  i18nKeyAttrRe.lastIndex = 0
  while ((m = i18nKeyAttrRe.exec(cleaned)) !== null) {
    const res = readStringExpr(cleaned, m.index + m[0].length)
    if (res) recordRef(res.value, rel)
  }
  propKeyRe.lastIndex = 0
  while ((m = propKeyRe.exec(cleaned)) !== null) {
    const res = readStringExpr(cleaned, m.index + m[0].length)
    if (res) recordRef(res.value, rel)
  }
}

const dynamicSources = [
  [
    'web/src/features/usage-logs/lib/audit-templates.ts',
    /:\s*(?=['"`])/g,
    'AUDIT_TEMPLATES',
  ],
  [
    'web/src/features/usage-logs/audit/lib/audit-field-labels.ts',
    /:\s*(?=['"`])/g,
    'AUDIT_FIELD_LABEL_KEYS',
  ],
  [
    'web/src/features/usage-logs/audit/lib/token-audit-operation.ts',
    /\b(?:key|namedKey)\s*:\s*(?=['"`])/g,
    null,
  ],
  [
    'web/src/features/channels/lib/advanced-custom-presets.ts',
    /\blabel\s*:\s*(?=['"`])/g,
    null,
  ],
  [
    'web/src/features/pricing/lib/billing-expr-vars.ts',
    /\blabel\s*:\s*(?=['"`])/g,
    null,
  ],
  [
    'web/src/features/channels/components/dialogs/channel-test-helpers.ts',
    /\blabel\s*:\s*(?=['"`])/g,
    null,
  ],
  [
    'web/src/features/channels/constants.ts',
    /\d+\s*:\s*(?=['"`])/g,
    'TYPE_TO_KEY_PROMPT',
  ],
  [
    'web/src/features/referral/member/commission-states.ts',
    /\blabel\s*:\s*(?=['"`])/g,
    null,
  ],
  [
    'web/src/features/channels/components/dialogs/param-override-presets.ts',
    /\b(?:label|description)\s*:\s*(?=['"`])/g,
    null,
  ],
  [
    'web/src/features/payment-admin/scenes/scene-editor.tsx',
    /\blabel\s*:\s*(?=['"`])/g,
    null,
  ],
  ['web/src/lib/billing-engine/visual.ts', /\bmessage\s*:\s*(?=['"`])/g, null],
  [
    'web/src/features/channels/lib/advanced-custom.ts',
    /\bmessage\s*:\s*/g,
    null,
  ],
  [
    'web/src/features/channels/lib/advanced-custom.ts',
    /\breturn\s+(?=['"`])/g,
    'validateRouteAuth',
  ],
  [
    'web/src/features/channels/lib/channel-form-schema.ts',
    /\baddRequiredIssue\s*\(\s*ctx\s*,\s*['"][^'"]+['"]\s*,\s*/g,
    null,
  ],
  [
    'web/src/features/channels/constants.ts',
    /:\s*(?=['"`])/g,
    'ERROR_MESSAGES',
  ],
]

for (const [relPath, re, blockMarker] of dynamicSources) {
  const full = resolve(repoRoot, relPath)
  if (!existsSync(full)) continue
  const cleaned = stripComments(readFileSync(full, 'utf8'), false)
  const slice = blockMarker ? extractBlock(cleaned, blockMarker) : cleaned
  re.lastIndex = 0
  let m
  while ((m = re.exec(slice)) !== null) {
    for (const val of readStringOrTernaryExpr(slice, m.index + m[0].length)) {
      recordRef(val, relPath)
    }
  }
}

let goFileCount = 0
const goDirs = [
  'common',
  'controller',
  'middleware',
  'model',
  'relay',
  'router',
  'service',
  'setting',
]
const goPatterns = [
  /\bcommon\.NewMessage\s*\(\s*(?=["`])/g,
  /\bcommon\.ApiErrorT\s*\(\s*[^,]+,\s*(?=["`])/g,
  /\bcommon\.ApiSuccessT\s*\(\s*[^,]+,\s*(?=["`])/g,
  /\bsecurityProofError\s*\(\s*[^,]+,\s*[^,]+,\s*(?=["`])/g,
  /\bwriteAccountStatusError\s*\(\s*[^,]+,\s*[^,]+,\s*(?=["`])/g,
  /"message_key"\s*:\s*(?=["`])/g,
  /\b(?:LabelKey|DescriptionKey)\s*:\s*(?=["`])/g,
]
// Inside package common, helpers are invoked without a `common.` qualifier.
const commonBareGoPatterns = [
  /(?<!\.)\bNewMessage\s*\(\s*(?=["`])/g,
  /(?<!\.)\bApiErrorT\s*\(\s*[^,]+,\s*(?=["`])/g,
  /(?<!\.)\bApiSuccessT\s*\(\s*[^,]+,\s*(?=["`])/g,
]
const PUBLIC_ZH_REQUIRED_FILES = new Set([
  'controller/user_auth.go',
  'controller/misc.go',
  'middleware/auth_origin.go',
  'middleware/turnstile-check.go',
  'web/src/lib/server-error-message.ts',
])
// Screens an anonymous visitor reaches. The console pack is not loaded for them,
// so every key these files use has to live in the public zh.json.
const PUBLIC_ZH_REQUIRED_PREFIXES = ['web/src/features/referral/public/']
const PUBLIC_ZH_REQUIRED_KEYS = [
  'Site is not open for registration',
  'Site referral is not enabled',
  'This account could not be verified',
  'This team is closed',
  'This team registration link has already been used',
  'This team registration link has been revoked',
  'This team registration link has expired',
  'Team name must contain 1 to 64 characters',
  'Model pricing is disabled',
  'This feature is currently disabled',
  'The referral program is not open',
  'This referral link is invalid',
  'Unable to issue the referral cookie right now',
  'Partner lead has already been processed',
  'Long passwords are unavailable until the password storage upgrade is complete.',
]
for (const dirName of goDirs) {
  const fullDir = resolve(repoRoot, dirName)
  if (!existsSync(fullDir)) continue
  const files = walkFiles(
    fullDir,
    (_full, name) => name.endsWith('.go') && !name.endsWith('_test.go')
  )
  goFileCount += files.length
  const patterns =
    dirName === 'common' ? [...goPatterns, ...commonBareGoPatterns] : goPatterns
  for (const file of files) {
    const rel = relative(repoRoot, file).replaceAll('\\', '/')
    const cleaned = stripComments(readFileSync(file, 'utf8'), true)
    for (const re of patterns) {
      re.lastIndex = 0
      let m
      while ((m = re.exec(cleaned)) !== null) {
        const res = readStringExpr(cleaned, m.index + m[0].length)
        if (res) recordRef(res.value, rel)
      }
    }
  }
}

for (const [key, locs] of referencedKeys.entries()) {
  if (!Object.hasOwn(english, key)) {
    problems.push(
      `source: missing locale key ${JSON.stringify(key)} (used in ${[...locs].slice(0, 3).join(', ')})`
    )
    continue
  }
  const publicLocs = [...locs].filter(
    (loc) =>
      PUBLIC_ZH_REQUIRED_FILES.has(loc) ||
      PUBLIC_ZH_REQUIRED_PREFIXES.some((prefix) => loc.startsWith(prefix))
  )
  if (publicLocs.length > 0 && !Object.hasOwn(zhPublic, key)) {
    problems.push(
      `zh.json: public-route key ${JSON.stringify(key)} must live in zh.json, not zh-console.json (used in ${publicLocs.slice(0, 3).join(', ')})`
    )
  }
}

for (const key of PUBLIC_ZH_REQUIRED_KEYS) {
  if (!Object.hasOwn(zhPublic, key)) {
    problems.push(
      `zh.json: public-route key ${JSON.stringify(key)} must live in zh.json, not zh-console.json`
    )
  }
}

if (problems.length > 0) {
  for (const problem of problems.slice(0, 100)) console.error(problem)
  if (problems.length > 100) {
    console.error(`... and ${problems.length - 100} more problem(s)`)
  }
  console.error(
    `i18n-check: ${problems.length} problem(s) across ${allKeys.length} keys (${referencedKeys.size} code-referenced keys scanned from ${tsFiles.length} TS/TSX + ${goFileCount} Go files).`
  )
  process.exit(1)
}

console.log(
  `i18n-check: ${allKeys.length} keys verified (zh public: ${Object.keys(zhPublic).length} keys / ${(zhPublicMinBytes / 1024).toFixed(1)} KiB, zh console: ${Object.keys(zhConsole).length} keys; ${referencedKeys.size} code refs across ${tsFiles.length} TS/TSX + ${goFileCount} Go files)`
)

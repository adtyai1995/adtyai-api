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
// 3. Every key has non-empty English and Simplified Chinese text, and no
//    translatable prose is left untranslated in Chinese.
// 4. The public `zh.json` payload stays within the 80 KiB minified budget.
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

import {
  BRAND_AND_LITERAL_KEYS,
  isLikelyUntranslated,
} from '../sync-i18n.mjs'

const webDir = resolve(import.meta.dirname, '../..')
const localesDir = resolve(webDir, 'src/i18n/locales')
const PUBLIC_ZH_MAX_MINIFIED_BYTES = 80 * 1024

// Brand, network, protocol, and technical names intentionally kept verbatim.
const ADTY_LITERAL_KEYS = [
  'ADTY AI',
  'AZURE_OPENAI_ENDPOINT',
  'USDT',
  'TRC20',
  'ERC20',
  'BEP20',
  'Polygon',
  'X Layer',
  'Base URL',
  'Claude Code',
  'Codex CLI',
  'Cherry Studio',
  'Doubao',
  'HTTP/1.1',
  'OpenAI SDK',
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
  '{{amount}} USDT (1 USDT = 1 USD)',
  '¥{{amount}} (1 USD = {{rate}} CNY)',
  '{{amount}} → {{net}} USDT',
  'models.dev ID',
  'token (unit)',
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

const english = readTranslations('en')
const zhPublic = readTranslations('zh')
const zhConsole = readTranslations('zh-console')

const problems = []

// 1. Ensure zh.json and zh-console.json do not duplicate keys.
for (const key of Object.keys(zhConsole)) {
  if (Object.hasOwn(zhPublic, key)) {
    problems.push(`zh-console: duplicate key already in zh.json ${JSON.stringify(key)}`)
  }
}

const zhCombined = { ...zhPublic, ...zhConsole }
const allKeys = [...new Set([...Object.keys(english), ...Object.keys(zhCombined)])]

// 2. Check completeness and translation quality across every active key.
for (const key of allKeys) {
  const enValue = english[key]
  const zhValue = zhCombined[key]
  if (typeof enValue !== 'string' || enValue.trim() === '') {
    problems.push(`en: missing ${JSON.stringify(key)}`)
  }
  if (typeof zhValue !== 'string' || zhValue.trim() === '') {
    problems.push(`zh: missing ${JSON.stringify(key)}`)
    continue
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

if (problems.length > 0) {
  for (const problem of problems) console.error(problem)
  console.error(
    `i18n-check: ${problems.length} problem(s) across ${allKeys.length} keys. Add translations (or, for a brand or technical name, add it to ADTY_LITERAL_KEYS).`
  )
  process.exit(1)
}

console.log(
  `i18n-check: ${allKeys.length} keys verified (zh public: ${Object.keys(zhPublic).length} keys / ${(zhPublicMinBytes / 1024).toFixed(1)} KiB, zh console: ${Object.keys(zhConsole).length} keys)`
)

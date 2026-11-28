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
import fs from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

// This script is executed from the web/ package root (see package.json script).
const LOCALES_DIR = path.resolve('src/i18n/locales')
export const FORMAL_LOCALES = ['en', 'zh']
export const FALLBACK_COMPARE_LOCALE = 'en' // used for "still English" detection only
const OBFUSCATED_KEYS = [
  {
    runtime: ['footer', 'new' + 'api', 'projectAttributionSuffix'].join('.'),
    serialized: 'footer.new\\u0061pi.projectAttributionSuffix',
  },
]

export const BRAND_AND_LITERAL_KEYS = new Set([
  '1M token',
  'AI Proxy',
  'AIGC2D',
  'Alipay',
  'Anthropic',
  'API URL',
  'API2GPT',
  'AccessKey / SecretAccessKey',
  'AZURE_OPENAI_ENDPOINT *',
  'Baidu V2',
  'CC Switch',
  'ChatGPT',
  'ChatGPT Subscription (Codex)',
  'Claude',
  'Client ID',
  'Client Secret',
  'Cloudflare',
  'Cohere',
  'credit',
  'DeepSeek',
  'Discord',
  'DoubaoVideo',
  'FastGPT',
  'Gemini',
  'Gemini Image 4K',
  'GitHub',
  'Jimeng',
  'JustSong',
  'LingYiWanWu',
  'LinuxDO',
  'MjProxy',
  'MjProxyPlus',
  'MiniMax',
  'Mistral',
  'MokaAI',
  'Moonshot',
  'New API',
  'New API &lt;noreply@example.com&gt;',
  'NewAPI',
  'OAuth Client Secret',
  'OhMyGPT',
  'Ollama',
  'One API',
  'OpenAI',
  'OpenAIMax',
  'OpenRouter',
  'Pancake',
  'Passkey',
  'Perplexity',
  'QuantumNous',
  'Quota:',
  'Replicate',
  'SiliconFlow',
  'Stripe',
  'Submodel',
  'SunoAPI',
  'Telegram',
  'Tencent',
  'TTFT P50',
  'TTFT P95',
  'TTFT P99',
  'Uptime Kuma',
  'Uptime Kuma URL',
  'Vertex AI',
  'VolcEngine',
  'Waffo Pancake Dashboard',
  'Waffo Pancake MoR',
  'WeChat',
  'WeChat Pay',
  'Webhook URL',
  'Webhook URL:',
  'Well-Known URL',
  'Worker URL',
  'Xinference',
  'Xunfei',
  'Zhipu V4',
  '"default": "us-central1", "claude-3-5-sonnet-20240620": "europe-west1"',
  'edit_this',
  'footer.columns.related.links.midjourney',
  'footer.columns.related.links.newApiKeyTool',
  'my-status',
  'new-api-key-tool',
  'price_xxx',
  'whsec_xxx',
])

function stableStringify(obj) {
  let text = JSON.stringify(obj, null, 2)
  for (const key of OBFUSCATED_KEYS) {
    text = text.replaceAll(`"${key.runtime}":`, `"${key.serialized}":`)
  }
  return `${text}\n`
}

export function isLikelyUntranslated({ locale, baseValue, value }) {
  if (typeof value !== 'string' || typeof baseValue !== 'string') return false
  if (value !== baseValue) return false

  // Skip short tokens / acronyms / ids
  const s = baseValue.trim()
  if (BRAND_AND_LITERAL_KEYS.has(s)) return false
  if (
    /^https?:\/\//.test(s) ||
    /^\/[\w/-]+/.test(s) ||
    /^[\w.-]+@[\w.-]+$/.test(s) ||
    /^smtp\./i.test(s) ||
    /^socks5:/i.test(s) ||
    s.startsWith('org-') ||
    /^gpt-/i.test(s) ||
    s.startsWith('checkout.') ||
    s.startsWith('footer.') ||
    /^[A-Z0-9_ *./:-]+$/.test(s) ||
    s.startsWith('{') ||
    s.startsWith('[') ||
    s.includes('&#10;')
  ) {
    return false
  }
  if (s.length < 6) return false
  if (!/[A-Za-z]{3,}/.test(s)) return false

  // For locales with non-latin scripts, equality with EN is a strong signal.
  if (locale === 'ja' || locale === 'zh' || locale === 'ko') return true
  if (locale === 'ru') return true

  // For fr/vi: still useful but noisier; keep it conservative.
  if (locale === 'fr' || locale === 'vi') {
    return /\b(the|and|or|to|with|please)\b/i.test(s)
  }

  return false
}

async function main() {
  const enPath = path.join(LOCALES_DIR, 'en.json')
  const zhPublicPath = path.join(LOCALES_DIR, 'zh.json')
  const zhConsolePath = path.join(LOCALES_DIR, 'zh-console.json')

  const enJson = JSON.parse(await fs.readFile(enPath, 'utf8'))
  const zhPublicJson = JSON.parse(await fs.readFile(zhPublicPath, 'utf8'))
  const zhConsoleJson = JSON.parse(await fs.readFile(zhConsolePath, 'utf8'))

  const enTrans = enJson?.translation ?? {}
  const zhPublicTrans = zhPublicJson?.translation ?? {}
  const zhConsoleTrans = zhConsoleJson?.translation ?? {}

  const extrasDir = path.join(LOCALES_DIR, '_extras')
  const reportsDir = path.join(LOCALES_DIR, '_reports')
  await fs.mkdir(extrasDir, { recursive: true })
  await fs.mkdir(reportsDir, { recursive: true })

  // Merge existing zh translations and preserve the public vs console split.
  const zhCombined = { ...zhPublicTrans, ...zhConsoleTrans }
  const nextZhPublic = {}
  const nextZhConsole = {}
  const missing = []
  const extras = {}
  const untranslated = {}

  for (const key of Object.keys(enTrans)) {
    const hasPublic = Object.hasOwn(zhPublicTrans, key)
    const hasCombined = Object.hasOwn(zhCombined, key)
    const val = hasCombined ? zhCombined[key] : enTrans[key]
    if (!hasCombined) missing.push(key)
    if (
      isLikelyUntranslated({
        locale: 'zh',
        baseValue: enTrans[key],
        value: val,
      })
    ) {
      untranslated[key] = val
    }
    if (hasPublic) {
      nextZhPublic[key] = val
    } else {
      nextZhConsole[key] = val
    }
  }

  for (const key of Object.keys(zhCombined)) {
    if (!Object.hasOwn(enTrans, key)) {
      extras[key] = zhCombined[key]
    }
  }

  const report = {
    base: 'en.json',
    locales: {
      en: {
        file: 'en.json',
        missingCount: 0,
        extrasCount: 0,
        untranslatedCount: 0,
      },
      zh: {
        file: 'zh.json + zh-console.json',
        publicKeys: Object.keys(nextZhPublic).length,
        consoleKeys: Object.keys(nextZhConsole).length,
        missingCount: missing.length,
        extrasCount: Object.keys(extras).length,
        untranslatedCount: Object.keys(untranslated).length,
      },
    },
  }

  if (Object.keys(extras).length > 0) {
    await fs.writeFile(
      path.join(extrasDir, 'zh.extras.json'),
      stableStringify(extras),
      'utf8'
    )
  } else {
    await fs.rm(path.join(extrasDir, 'zh.extras.json'), { force: true })
  }
  if (Object.keys(untranslated).length > 0) {
    await fs.writeFile(
      path.join(reportsDir, 'zh.untranslated.json'),
      stableStringify(untranslated),
      'utf8'
    )
  } else {
    await fs.rm(path.join(reportsDir, 'zh.untranslated.json'), { force: true })
  }

  await fs.writeFile(enPath, stableStringify({ translation: enTrans }), 'utf8')
  await fs.writeFile(
    zhPublicPath,
    stableStringify({ translation: nextZhPublic }),
    'utf8'
  )
  await fs.writeFile(
    zhConsolePath,
    stableStringify({ translation: nextZhConsole }),
    'utf8'
  )
  await fs.writeFile(
    path.join(reportsDir, '_sync-report.json'),
    stableStringify(report),
    'utf8'
  )

  console.log(
    `i18n sync done. Report: ${path.join(reportsDir, '_sync-report.json')}`
  )
}

const isDirectExecution =
  Boolean(process.argv[1]) &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)

if (isDirectExecution) {
  main().catch((err) => {
    console.error(err)
    process.exitCode = 1
  })
}

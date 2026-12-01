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
import i18next from 'i18next'
import { Lexer, type MarkedToken, type Token } from 'marked'
import { z } from 'zod'

import type { MarketplacePlugin } from '../types'
import {
  createExternalFetchSignal,
  readResponseBytesWithLimit,
  ResponseTooLargeError,
} from './external-fetch'
import {
  DEFAULT_MARKETPLACE_INDEX_URL,
  GITHUB_MARKETPLACE_INDEX_URL,
  findMarketplaceVersion,
  resolvePluginSourceUrl,
} from './marketplace'

export const CHANGELOG_CATEGORIES = [
  'Added',
  'Changed',
  'Deprecated',
  'Removed',
  'Fixed',
  'Security',
  'Migration',
] as const
export type ChangelogCategory = (typeof CHANGELOG_CATEGORIES)[number]
export type PluginChangelog = {
  plugin: string
  version: string
  locale: string
  sourceUrl: string
  sections: { category: ChangelogCategory; markdown: string }[]
}

type ChangelogIdentity = { plugin: string; version: string; locale: string }
const MAX_CHANGELOG_BYTES = 256 * 1024
const metadataSchema = z
  .object({
    changelogVersion: z.literal(1),
    plugin: z.string().min(1),
    version: z.string().min(1),
    locale: z.string().min(1),
    translations: z.record(z.string(), z.string()).optional(),
  })
  .strict()

/** Translate the app's language aliases to canonical release-note language tags. */
export function changelogLocale(language: string): string {
  const normalized = language.trim().replaceAll('_', '-').toLowerCase()
  if (['zh', 'zhcn', 'zh-cn', 'zh-hans'].includes(normalized)) return 'zh-CN'
  if (['zhtw', 'zh-tw', 'zh-hant'].includes(normalized)) return 'zh-TW'
  try {
    return Intl.getCanonicalLocales(normalized)[0] ?? 'en'
  } catch {
    return 'en'
  }
}

/** Resolve the sidecar for an index-registered version, including the official proxy index. */
export function resolvePluginChangelogUrl(
  indexUrl: string,
  plugin: MarketplacePlugin,
  version: string
): string | null {
  const entry = findMarketplaceVersion(plugin, version)
  if (!entry) return null
  const source = resolvePluginSourceUrl(indexUrl, entry.path)
  if (!source) return null
  const url = new URL(source)
  if (url.username || url.password || !url.pathname.endsWith('/plugin.js')) {
    return null
  }
  // The official website rewrites plugin paths into download API URLs. Its
  // release sidecars still live beside the same key/version in the official repo.
  if (indexUrl.trim() === DEFAULT_MARKETPLACE_INDEX_URL) {
    if (
      ![plugin.key, version].every(
        (id) => /^[A-Za-z0-9._-]+$/.test(id) && id !== '.' && id !== '..'
      )
    ) {
      return null
    }
    const expected = new URL(`${plugin.key}/${version}/plugin.js`, indexUrl)
    if (url.pathname !== expected.pathname) return null
    return new URL(
      `plugins/tasks/${plugin.key}/${version}/CHANGELOG.md`,
      GITHUB_MARKETPLACE_INDEX_URL
    ).href
  }
  return new URL('CHANGELOG.md', url).href
}

function changelogError(key: string): Error {
  return new Error(i18next.isInitialized ? i18next.t(key) : key)
}

/** No HTML, images, task checkboxes or nested blocks can become marketplace content. */
function validateChangelogInline(tokens: Token[], depth = 0): void {
  if (depth > 32) {
    throw changelogError('Changelog inline nesting exceeds the limit')
  }
  for (const token of tokens as MarkedToken[]) {
    switch (token.type) {
      case 'text':
        if (token.tokens) validateChangelogInline(token.tokens, depth + 1)
        break
      case 'escape':
      case 'codespan':
      case 'br':
        break
      case 'strong':
      case 'em':
      case 'del':
      case 'link':
        validateChangelogInline(token.tokens, depth + 1)
        break
      default:
        throw changelogError('Unsupported changelog content')
    }
  }
}

function parseFrontmatterScalar(
  raw: string,
  allowNumber: boolean
): string | number {
  const value = raw.trim()
  if (!value) throw changelogError('Invalid changelog metadata')
  if (/^[&*!{[|>]/.test(value)) {
    throw changelogError('Invalid changelog metadata')
  }
  if (value.startsWith('"')) {
    if (!value.endsWith('"') || value.length < 2) {
      throw changelogError('Invalid changelog metadata')
    }
    try {
      const parsed: unknown = JSON.parse(value)
      if (typeof parsed !== 'string') {
        throw changelogError('Invalid changelog metadata')
      }
      return parsed
    } catch {
      throw changelogError('Invalid changelog metadata')
    }
  }
  if (value.startsWith("'")) {
    if (!value.endsWith("'") || value.length < 2) {
      throw changelogError('Invalid changelog metadata')
    }
    const inner = value.slice(1, -1)
    if (/(?<!')'(?!')/.test(inner.replaceAll("''", ''))) {
      throw changelogError('Invalid changelog metadata')
    }
    return inner.replaceAll("''", "'")
  }
  if (value.includes(' #') || value.includes('\t')) {
    throw changelogError('Invalid changelog metadata')
  }
  if (allowNumber && /^\d+$/.test(value)) {
    return Number(value)
  }
  return value
}

function parseKeySegment(rawKey: string): string {
  const trimmed = rawKey.trim()
  if (!trimmed) throw changelogError('Invalid changelog metadata')
  if (
    (trimmed.startsWith('"') && trimmed.endsWith('"')) ||
    (trimmed.startsWith("'") && trimmed.endsWith("'"))
  ) {
    return String(parseFrontmatterScalar(trimmed, false))
  }
  if (!/^[A-Za-z0-9._-]+$/.test(trimmed)) {
    throw changelogError('Invalid changelog metadata')
  }
  return trimmed
}

/** Strict minimal YAML frontmatter parser for plugin CHANGELOG metadata (no aliases/tags/flow). */
function parseChangelogFrontmatter(lines: string[]): Record<string, unknown> {
  const result: Record<string, unknown> = {}
  let currentMapKey: string | null = null
  let currentMapIndent = 0

  for (const rawLine of lines) {
    if (!rawLine.trim() || rawLine.trimStart().startsWith('#')) {
      continue
    }
    if (rawLine.startsWith('\t')) {
      throw changelogError('Invalid changelog metadata')
    }
    const indent = rawLine.length - rawLine.trimStart().length
    const trimmed = rawLine.trim()
    const colonIdx = trimmed.indexOf(':')
    if (colonIdx <= 0) {
      throw changelogError('Invalid changelog metadata')
    }
    const key = parseKeySegment(trimmed.slice(0, colonIdx))
    const rest = trimmed.slice(colonIdx + 1).trim()

    if (indent === 0) {
      currentMapKey = null
      currentMapIndent = 0
      if (Object.hasOwn(result, key)) {
        throw changelogError('Invalid changelog metadata')
      }
      if (!rest) {
        if (key !== 'translations') {
          throw changelogError('Invalid changelog metadata')
        }
        result[key] = {}
        currentMapKey = key
      } else {
        result[key] = parseFrontmatterScalar(rest, key === 'changelogVersion')
      }
      continue
    }

    if (!currentMapKey) {
      throw changelogError('Invalid changelog metadata')
    }
    if (currentMapIndent === 0) {
      currentMapIndent = indent
    } else if (indent !== currentMapIndent) {
      throw changelogError('Invalid changelog metadata')
    }
    if (!rest) {
      throw changelogError('Invalid changelog metadata')
    }
    const mapObj = result[currentMapKey] as Record<string, string>
    if (Object.hasOwn(mapObj, key)) {
      throw changelogError('Invalid changelog metadata')
    }
    mapObj[key] = String(parseFrontmatterScalar(rest, false))
  }

  return result
}

export function parsePluginChangelog(
  text: string,
  identity: ChangelogIdentity,
  sourceUrl: string
): { document: PluginChangelog; translations: Record<string, string> } {
  if (new TextEncoder().encode(text).length > MAX_CHANGELOG_BYTES) {
    throw changelogError('Changelog exceeds the size limit')
  }
  const lines = text.replaceAll('\r\n', '\n').split('\n')
  const end = lines.indexOf('---', 1)
  if (lines[0] !== '---' || end < 1) {
    throw changelogError('Missing changelog metadata')
  }
  const metadata = metadataSchema.parse(
    parseChangelogFrontmatter(lines.slice(1, end))
  )
  if (
    metadata.plugin !== identity.plugin ||
    metadata.version !== identity.version ||
    metadata.locale !== identity.locale
  ) {
    throw changelogError(
      'Changelog identity does not match the selected version'
    )
  }
  if (
    Intl.getCanonicalLocales(metadata.locale)[0] !== metadata.locale ||
    (metadata.locale !== 'en' && metadata.translations !== undefined)
  ) {
    throw changelogError('Invalid changelog locale')
  }
  const translations = metadata.translations ?? {}
  for (const [locale, file] of Object.entries(translations)) {
    if (
      locale === 'en' ||
      Intl.getCanonicalLocales(locale)[0] !== locale ||
      file !== `CHANGELOG.${locale}.md`
    ) {
      throw changelogError('Invalid changelog translation filename')
    }
  }
  const tokens = Lexer.lex(lines.slice(end + 1).join('\n'), {
    gfm: true,
  }).filter((token) => token.type !== 'space') as MarkedToken[]
  const title = tokens[0]
  const release = tokens[1]
  if (
    title?.type !== 'heading' ||
    title.depth !== 1 ||
    title.text !== 'Changelog' ||
    release?.type !== 'heading' ||
    release.depth !== 2 ||
    release.text !== `[${identity.version}]`
  ) {
    throw changelogError('Invalid changelog release heading')
  }
  const sections: PluginChangelog['sections'] = []
  let previousCategory = -1
  for (let i = 2; i < tokens.length; i += 2) {
    const heading = tokens[i]
    const list = tokens[i + 1]
    if (
      heading?.type !== 'heading' ||
      heading.depth !== 3 ||
      list?.type !== 'list' ||
      list.ordered ||
      !list.items.length
    ) {
      throw changelogError('Invalid changelog category or list')
    }
    const categoryIndex = (CHANGELOG_CATEGORIES as readonly string[]).indexOf(
      heading.text
    )
    if (categoryIndex <= previousCategory) {
      throw changelogError('Invalid changelog category order')
    }
    previousCategory = categoryIndex
    for (const item of list.items) {
      const blocks = item.tokens.filter(
        (token) => token.type !== 'space'
      ) as MarkedToken[]
      const paragraph = blocks[0]
      if (
        item.task ||
        blocks.length !== 1 ||
        (paragraph?.type !== 'text' && paragraph?.type !== 'paragraph') ||
        !paragraph.text.trim() ||
        !paragraph.tokens
      ) {
        throw changelogError(
          'Changelog entries must be nonempty inline paragraphs'
        )
      }
      validateChangelogInline(paragraph.tokens)
    }
    sections.push({
      category: CHANGELOG_CATEGORIES[categoryIndex],
      markdown: list.raw,
    })
  }
  if (!sections.some((section) => section.category !== 'Migration')) {
    throw changelogError('Changelog must contain a change')
  }
  return { document: { ...identity, sourceUrl, sections }, translations }
}

async function fetchChangelogFile(
  url: string,
  signal: AbortSignal
): Promise<string | null> {
  signal.throwIfAborted()
  const response = await fetch(url, {
    signal,
    credentials: 'omit',
    redirect: 'error',
    referrerPolicy: 'no-referrer',
  })
  if (response.status === 404) {
    await response.body?.cancel()
    return null
  }
  if (!response.ok) {
    await response.body?.cancel()
    throw changelogError('Changelog download failed')
  }
  let bytes: Uint8Array<ArrayBuffer>
  try {
    bytes = await readResponseBytesWithLimit(response, MAX_CHANGELOG_BYTES)
  } catch (error) {
    if (error instanceof ResponseTooLargeError) {
      throw changelogError('Changelog exceeds the size limit')
    }
    throw error
  }
  return new TextDecoder('utf-8', { fatal: true }).decode(bytes)
}

export async function fetchPluginChangelog(options: {
  indexUrl: string
  plugin: MarketplacePlugin
  version: string
  language: string
  signal: AbortSignal
}): Promise<PluginChangelog | null> {
  const url = resolvePluginChangelogUrl(
    options.indexUrl,
    options.plugin,
    options.version
  )
  if (!url) {
    throw changelogError('No changelog path for the selected version')
  }
  const signal = createExternalFetchSignal(options.signal)
  const text = await fetchChangelogFile(url, signal)
  if (text === null) return null
  const identity = {
    plugin: options.plugin.key,
    version: options.version,
    locale: 'en',
  }
  const canonical = parsePluginChangelog(text, identity, url)
  const locale = changelogLocale(options.language)
  const filename = canonical.translations[locale]
  if (filename) {
    try {
      const translatedUrl = new URL(filename, url).href
      const translation = await fetchChangelogFile(translatedUrl, signal)
      if (translation !== null) {
        const translated = parsePluginChangelog(
          translation,
          { ...identity, locale },
          translatedUrl
        )
        if (
          translated.document.sections.length ===
            canonical.document.sections.length &&
          translated.document.sections.every(
            (section, i) =>
              section.category === canonical.document.sections[i].category
          )
        ) {
          return translated.document
        }
      }
    } catch {
      // A missing, invalid or unavailable translation always falls back to English.
      options.signal.throwIfAborted()
    }
  }
  return canonical.document
}

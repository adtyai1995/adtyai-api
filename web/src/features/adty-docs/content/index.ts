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
import type { ContentLang } from '@/lib/adty-lang'
import { subsiteDocument } from '@/lib/subsite-document'

/** Doc pages in sidebar order; doc-page.tsx holds their titles. */
export const DOC_PAGES = [
  'quickstart',
  'models',
  'roles',
  'claude-code',
  'codex-cli',
  'cherry-studio',
  'openai-sdk',
  'agents',
  'errors-and-limits',
  'faq',
] as const

export type DocSlug = (typeof DOC_PAGES)[number]

export type DocPack = Record<DocSlug, string>

export const DEFAULT_DOC_SLUG: DocSlug = 'quickstart'

const MAIN_SITE_ONLY_DOC_SLUGS: readonly DocSlug[] = ['roles']

export function isMainSiteOnlyDocSlug(slug: DocSlug): boolean {
  return MAIN_SITE_ONLY_DOC_SLUGS.includes(slug)
}

export function getVisibleDocPages(
  isSubsite = Boolean(subsiteDocument())
): DocSlug[] {
  return isSubsite
    ? DOC_PAGES.filter((slug) => !isMainSiteOnlyDocSlug(slug))
    : [...DOC_PAGES]
}

export function isDocPageVisible(
  value: string,
  isSubsite = Boolean(subsiteDocument())
): value is DocSlug {
  if (!isDocSlug(value)) return false
  if (isSubsite && isMainSiteOnlyDocSlug(value)) return false
  return true
}

export function isDocSlug(value: string): value is DocSlug {
  return DOC_PAGES.some((slug) => slug === value)
}

const loadedPacks: Partial<Record<ContentLang, DocPack>> = {}
const pendingLoads: Partial<Record<ContentLang, Promise<DocPack>>> = {}

async function importDocPack(lang: ContentLang): Promise<DocPack> {
  if (lang === 'zh-CN') {
    const mod = await import('./zh-CN')
    return mod.ZH_CN_DOCS
  }
  const mod = await import('./en')
  return mod.EN_DOCS
}

/** Returns the already-loaded language pack synchronously if cached. */
export function getCachedDocPack(lang: ContentLang): DocPack | undefined {
  return loadedPacks[lang]
}

/** Lazily loads and caches all markdown docs for a single content language. */
export function loadDocPack(lang: ContentLang): Promise<DocPack> {
  const cached = loadedPacks[lang]
  if (cached) return Promise.resolve(cached)
  const pending = pendingLoads[lang]
  if (pending) return pending

  const promise = importDocPack(lang)
    .then((pack) => {
      loadedPacks[lang] = pack
      return pack
    })
    .finally(() => {
      delete pendingLoads[lang]
    })

  pendingLoads[lang] = promise
  return promise
}

/** Triggers background loading for a language pack without throwing. */
export function prefetchDocPack(lang: ContentLang): void {
  void loadDocPack(lang).catch(() => undefined)
}

/** Loads one page in the reader's language on demand. */
export async function loadDocMarkdown(
  slug: DocSlug,
  lang: ContentLang
): Promise<string> {
  const pack = await loadDocPack(lang)
  return pack[slug]
}

/** Replaces {{BASE_URL}} with the site's API address (no trailing slash). */
export function fillDocPlaceholders(markdown: string, baseUrl: string): string {
  const effectiveBaseUrl = baseUrl.trim() || '<BASE_URL>'
  const tenant = subsiteDocument()
  if (!tenant) {
    return markdown.replaceAll('{{BASE_URL}}', () => effectiveBaseUrl)
  }
  // Character references keep names literal even inside Markdown tables or links.
  const displayName = Array.from(
    tenant.name,
    (char) => `&#${char.codePointAt(0)};`
  ).join('')
  const values: Record<string, string> = {
    '{{BASE_URL}}': effectiveBaseUrl,
    'name = "ADTY AI"': `name = ${JSON.stringify(tenant.name)}`,
    '`ADTY AI`': displayName,
    'ADTY AI': displayName,
    adtyai: `site${tenant.id}`,
    ADTYAI: `SITE${tenant.id}`,
  }
  return markdown.replaceAll(
    /\{\{BASE_URL\}\}|name = "ADTY AI"|`ADTY AI`|ADTY AI|adtyai|ADTYAI/g,
    (key) => values[key]
  )
}

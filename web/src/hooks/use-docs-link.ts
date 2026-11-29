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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { useStatus } from '@/hooks/use-status'
import { normalizeInterfaceLanguage } from '@/i18n/languages'

export type ResolvedDocsLink = {
  href: string
  external: boolean
  reloadDocument: boolean
}

function isHttpUrl(raw: string): boolean {
  try {
    const parsed = new URL(raw)
    return (
      (parsed.protocol === 'http:' || parsed.protocol === 'https:') &&
      parsed.hostname.length > 0
    )
  } catch {
    return false
  }
}

/**
 * Rewrite same-domain `/docs` paths to `/docs/zh-cn` when Simplified Chinese
 * is active (unless already under `/docs/zh-cn`). English keeps `/docs/...`.
 */
export function localizeDocsPath(
  path: string,
  language?: string | null
): string {
  const trimmed = path.trim()
  if (!/^\/docs(?=\/|$|[?#])/.test(trimmed)) return trimmed
  if (normalizeInterfaceLanguage(language) !== 'zhCN') return trimmed
  const rest = trimmed.slice('/docs'.length)
  if (/^\/zh-cn(?=\/|$|[?#])/i.test(rest)) return trimmed
  return `/docs/zh-cn${rest}`
}

/**
 * Resolves the documentation target for the current site from /api/status:
 * 1. Explicit external http(s) docs_link (main site or subsite brand override)
 * 2. Mounted static white-label /docs/ (or /docs/zh-cn/ for Chinese)
 */
export function resolveDocsLink(
  status: Record<string, unknown> | null | undefined,
  language?: string | null,
  path = '/docs/'
): ResolvedDocsLink {
  const rawDocsLink =
    typeof status?.docs_link === 'string' ? status.docs_link.trim() : ''
  if (rawDocsLink && isHttpUrl(rawDocsLink)) {
    return {
      href: rawDocsLink,
      external: true,
      reloadDocument: false,
    }
  }
  const activeLanguage =
    language ?? i18next.resolvedLanguage ?? i18next.language
  return {
    href: localizeDocsPath(path, activeLanguage),
    external: false,
    reloadDocument: true,
  }
}

export function useDocsLink(path = '/docs/'): ResolvedDocsLink {
  const { status } = useStatus()
  const { i18n } = useTranslation()
  const language = i18n?.resolvedLanguage || i18n?.language
  return useMemo(
    () =>
      resolveDocsLink(
        status as Record<string, unknown> | null | undefined,
        language,
        path
      ),
    [status, language, path]
  )
}

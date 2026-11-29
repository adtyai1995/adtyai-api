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
import DOMPurify, { type Config, type ElementHook } from 'dompurify'

import { escapeHtml } from '@/lib/html-escape'
import { toSafeImagePreviewUrl } from '@/lib/safe-image-url'

export { escapeHtml }

const allowedAttributes = ['checked', 'class', 'disabled', 'target']

const SAFE_CODE_LANGUAGE_CLASS = /^language-[a-z0-9_+-]+$/i

const forbiddenMarkdownTags = [
  'form',
  'textarea',
  'select',
  'option',
  'button',
  'iframe',
  'object',
  'embed',
  'base',
  'link',
  'meta',
  'script',
  'style',
]

const sanitizeOptions = {
  ADD_ATTR: allowedAttributes,
  FORBID_ATTR: ['style', 'id'],
  FORBID_TAGS: forbiddenMarkdownTags,
} satisfies Config

const ALLOWED_LINK_PROTOCOLS = new Set(['http:', 'https:', 'mailto:'])

export function sanitizeMarkdownHref(
  rawHref: string,
  baseUrl?: string
): { href: string; isAnchor: boolean } | null {
  const cleaned = rawHref.replaceAll(/[\u0000-\u001F\u007F]+/g, '').trim()
  if (!cleaned) {
    return null
  }
  if (cleaned.startsWith('#')) {
    return { href: cleaned, isAnchor: true }
  }
  if (baseUrl) {
    try {
      const resolved = new URL(cleaned, baseUrl)
      if (ALLOWED_LINK_PROTOCOLS.has(resolved.protocol)) {
        return { href: resolved.href, isAnchor: false }
      }
    } catch {
      return null
    }
    return null
  }
  if (/^\/(?![/\\])/.test(cleaned)) {
    try {
      const probe = new URL(cleaned, 'https://markdown.invalid')
      if (probe.origin === 'https://markdown.invalid') {
        return { href: cleaned, isAnchor: false }
      }
    } catch {
      return null
    }
  }
  try {
    const parsed = new URL(cleaned)
    if (ALLOWED_LINK_PROTOCOLS.has(parsed.protocol)) {
      return { href: parsed.href, isAnchor: false }
    }
  } catch {
    return null
  }
  return null
}

export function sanitizeMarkdownImageSrc(
  rawSrc: string,
  baseUrl?: string
): string | null {
  const cleaned = rawSrc.replaceAll(/[\u0000-\u001F\u007F]+/g, '').trim()
  if (!cleaned || cleaned.startsWith('#')) {
    return null
  }
  if (cleaned.includes('\\') || cleaned.startsWith('//')) {
    return null
  }

  const lower = cleaned.toLowerCase()
  if (lower.startsWith('data:') || lower.startsWith('blob:')) {
    return toSafeImagePreviewUrl(cleaned)
  }

  if (baseUrl) {
    try {
      const resolved = new URL(cleaned, baseUrl)
      if (resolved.protocol !== 'http:' && resolved.protocol !== 'https:') {
        return null
      }
      return toSafeImagePreviewUrl(resolved.href)
    } catch {
      return null
    }
  }

  return toSafeImagePreviewUrl(cleaned)
}

function hardenMarkdownNode(node: Element, baseUrl: string | undefined): void {
  const tag = node.tagName.toLowerCase()

  if (tag === 'input') {
    const isDisabledCheckbox =
      node.getAttribute('type')?.toLowerCase() === 'checkbox' &&
      node.hasAttribute('disabled')
    if (!isDisabledCheckbox) {
      node.remove()
      return
    }
    const isChecked = node.hasAttribute('checked')
    for (const attr of [...node.attributes]) {
      node.removeAttribute(attr.name)
    }
    node.setAttribute('type', 'checkbox')
    node.setAttribute('disabled', '')
    if (isChecked) {
      node.setAttribute('checked', '')
    }
    return
  }

  if (node.hasAttribute('checked')) {
    node.removeAttribute('checked')
  }
  if (node.hasAttribute('disabled')) {
    node.removeAttribute('disabled')
  }

  if (node.hasAttribute('class')) {
    const tokens = (node.getAttribute('class') ?? '')
      .split(/\s+/)
      .filter(Boolean)
    if (tag === 'hr') {
      if (tokens.includes('markdown-page-break')) {
        node.setAttribute('class', 'markdown-page-break')
      } else {
        node.removeAttribute('class')
      }
    } else if (tag === 'code') {
      const safeClasses = tokens.filter((token) =>
        SAFE_CODE_LANGUAGE_CLASS.test(token)
      )
      if (safeClasses.length > 0) {
        node.setAttribute('class', safeClasses.join(' '))
      } else {
        node.removeAttribute('class')
      }
    } else {
      node.removeAttribute('class')
    }
  }

  if (tag === 'img') {
    const rawSrc = node.getAttribute('src')
    const safeSrc =
      rawSrc !== null ? sanitizeMarkdownImageSrc(rawSrc, baseUrl) : null
    if (safeSrc) {
      node.setAttribute('src', safeSrc)
    } else {
      node.removeAttribute('src')
    }
    node.removeAttribute('target')
    node.removeAttribute('rel')
    return
  }

  if (tag === 'a') {
    const rawHref = node.getAttribute('href')
    const resolved =
      rawHref !== null ? sanitizeMarkdownHref(rawHref, baseUrl) : null
    if (!resolved) {
      node.removeAttribute('href')
      node.removeAttribute('target')
      node.removeAttribute('rel')
    } else if (resolved.isAnchor) {
      node.setAttribute('href', resolved.href)
      node.removeAttribute('target')
      node.removeAttribute('rel')
    } else {
      node.setAttribute('href', resolved.href)
      node.setAttribute('target', '_blank')
      node.setAttribute('rel', 'noopener noreferrer')
    }
    return
  }

  if (node.hasAttribute('target')) {
    node.removeAttribute('target')
  }
  if (node.hasAttribute('rel')) {
    node.removeAttribute('rel')
  }
}

export function sanitizeParsedMarkdownHtml(
  parsedHtml: string,
  baseUrl?: string
): string {
  // SPA-only: fail closed when DOMPurify is unavailable instead of maintaining a hand-rolled HTML tokenizer.
  if (!DOMPurify.isSupported) {
    return escapeHtml(parsedHtml)
  }

  const hook: ElementHook = (currentNode) => {
    hardenMarkdownNode(currentNode, baseUrl)
  }
  DOMPurify.addHook('afterSanitizeAttributes', hook)
  try {
    return DOMPurify.sanitize(parsedHtml, sanitizeOptions)
  } finally {
    DOMPurify.removeHook('afterSanitizeAttributes', hook)
  }
}

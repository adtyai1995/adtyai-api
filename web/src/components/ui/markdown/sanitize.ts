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

import type { KatexRenderer } from './katex-loader'

export type TrustedBlockCollector = {
  nonce: string
  blocks: string[]
  katexRender: KatexRenderer | null
}

const allowedAttributes = [
  'checked',
  'class',
  'data-md-trusted',
  'disabled',
  'target',
]

const SAFE_CODE_LANGUAGE_CLASS = /^language-[a-z0-9_+-]+$/i

const internalVisualAttributes = [
  'aria-hidden',
  'class',
  'd',
  'dominant-baseline',
  'dy',
  'fill',
  'height',
  'offset',
  'points',
  'preserveAspectRatio',
  'preserveaspectratio',
  'r',
  'rx',
  'ry',
  'stroke',
  'stroke-dasharray',
  'stroke-width',
  'text-anchor',
  'viewBox',
  'viewbox',
  'width',
  'x',
  'x1',
  'x2',
  'xmlns',
  'y',
  'y1',
  'y2',
]

const internalVisualTags = [
  'annotation',
  'circle',
  'defs',
  'ellipse',
  'line',
  'math',
  'mfrac',
  'mi',
  'mn',
  'mo',
  'mover',
  'mpadded',
  'mrow',
  'mspace',
  'msqrt',
  'mstyle',
  'msub',
  'msubsup',
  'msup',
  'mtable',
  'mtd',
  'mtext',
  'mtr',
  'path',
  'polygon',
  'rect',
  'semantics',
  'stop',
  'svg',
  'text',
  'tspan',
]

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

const forbiddenInternalTags = ['input', ...forbiddenMarkdownTags]

const sanitizeOptions = {
  ADD_ATTR: allowedAttributes,
  FORBID_ATTR: ['style', 'id'],
  FORBID_TAGS: forbiddenMarkdownTags,
} satisfies Config

export const katexSanitizeOptions = {
  ADD_ATTR: [...internalVisualAttributes, 'style'],
  ADD_TAGS: internalVisualTags,
  FORBID_ATTR: ['id'],
  FORBID_TAGS: forbiddenInternalTags,
} satisfies Config

const ALLOWED_LINK_PROTOCOLS = new Set(['http:', 'https:', 'mailto:'])

let placeholderCounter = 0

function createRandomTokenSegment(): string {
  if (typeof globalThis.crypto?.randomUUID === 'function') {
    return globalThis.crypto.randomUUID().replaceAll('-', '')
  }
  if (typeof globalThis.crypto?.getRandomValues === 'function') {
    const bytes = new Uint8Array(16)
    globalThis.crypto.getRandomValues(bytes)
    return [...bytes].map((byte) => byte.toString(16).padStart(2, '0')).join('')
  }
  return `${Date.now().toString(36)}-${placeholderCounter.toString(36)}`
}

export function createPlaceholderNonce(markdown: string): string {
  let nonce = ''
  do {
    placeholderCounter += 1
    nonce = `md-trusted-${placeholderCounter}-${createRandomTokenSegment()}`
  } while (markdown.includes(nonce))
  return nonce
}

export function sanitizeInternalVisualHtml(
  html: string,
  options: Config
): string {
  if (!DOMPurify.isSupported) {
    return escapeHtml(html)
  }
  return DOMPurify.sanitize(html, options)
}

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

function isValidTrustedSlot(
  tag: string,
  token: string,
  collector: TrustedBlockCollector
): boolean {
  if (tag !== 'div' && tag !== 'span') {
    return false
  }
  const prefix = `${collector.nonce}-`
  if (!token.startsWith(prefix)) {
    return false
  }
  const index = Number(token.slice(prefix.length))
  return (
    Number.isInteger(index) && index >= 0 && index < collector.blocks.length
  )
}

function hardenMarkdownNode(
  node: Element,
  baseUrl: string | undefined,
  collector: TrustedBlockCollector
): void {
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

  if (node.hasAttribute('data-md-trusted')) {
    const token = node.getAttribute('data-md-trusted') ?? ''
    if (!isValidTrustedSlot(tag, token, collector)) {
      node.removeAttribute('data-md-trusted')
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

function expandTrustedBlocks(
  html: string,
  collector: TrustedBlockCollector
): string {
  if (collector.blocks.length === 0) {
    return html
  }

  if (typeof document !== 'undefined') {
    const template = document.createElement('template')
    template.innerHTML = html
    const prefix = `${collector.nonce}-`
    template.content.querySelectorAll('[data-md-trusted]').forEach((node) => {
      const token = node.getAttribute('data-md-trusted') ?? ''
      if (!token.startsWith(prefix)) {
        node.removeAttribute('data-md-trusted')
        return
      }
      const index = Number(token.slice(prefix.length))
      const blockHtml =
        Number.isInteger(index) && index >= 0 && index < collector.blocks.length
          ? collector.blocks[index]
          : undefined
      if (blockHtml === undefined) {
        node.remove()
        return
      }
      const fragmentTemplate = document.createElement('template')
      fragmentTemplate.innerHTML = blockHtml
      node.replaceWith(fragmentTemplate.content)
    })
    return template.innerHTML
  }

  return html
}

export function sanitizeParsedMarkdownHtml(
  parsedHtml: string,
  baseUrl: string | undefined,
  collector: TrustedBlockCollector
): string {
  // SPA-only: fail closed when DOMPurify is unavailable instead of maintaining a hand-rolled HTML tokenizer.
  if (!DOMPurify.isSupported) {
    return escapeHtml(parsedHtml)
  }

  const hook: ElementHook = (currentNode) => {
    hardenMarkdownNode(currentNode, baseUrl, collector)
  }
  DOMPurify.addHook('afterSanitizeAttributes', hook)
  let sanitized = ''
  try {
    sanitized = DOMPurify.sanitize(parsedHtml, sanitizeOptions)
  } finally {
    DOMPurify.removeHook('afterSanitizeAttributes', hook)
  }
  return expandTrustedBlocks(sanitized, collector)
}

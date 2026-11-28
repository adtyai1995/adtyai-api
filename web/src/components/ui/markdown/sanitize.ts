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

import { toSafeImagePreviewUrl } from '@/lib/safe-image-url'

import type { KatexRenderer } from './katex-loader'

export type TrustedBlockCollector = {
  nonce: string
  idPrefix: string
  diagramIndex: number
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
  'data-diagram',
  'dominant-baseline',
  'dy',
  'fill',
  'height',
  'marker-end',
  'markerHeight',
  'markerUnits',
  'markerWidth',
  'markerheight',
  'markerunits',
  'markerwidth',
  'offset',
  'orient',
  'points',
  'preserveAspectRatio',
  'preserveaspectratio',
  'r',
  'refX',
  'refY',
  'refx',
  'refy',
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
  'marker',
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

export const diagramSanitizeOptions = {
  ADD_ATTR: [...internalVisualAttributes, 'id'],
  ADD_TAGS: internalVisualTags,
  FORBID_ATTR: ['style'],
  FORBID_TAGS: forbiddenInternalTags,
} satisfies Config

const ALLOWED_LINK_PROTOCOLS = new Set(['http:', 'https:', 'mailto:'])

const SSR_DROP_SUBTREE_TAGS = new Set([
  'script',
  'style',
  'svg',
  'math',
  'iframe',
  'object',
  'embed',
  'form',
  'textarea',
  'select',
  'option',
  'button',
  'noscript',
  'template',
])

const SSR_ALLOWED_TAGS = new Set([
  'a',
  'abbr',
  'b',
  'blockquote',
  'br',
  'code',
  'dd',
  'del',
  'details',
  'div',
  'dl',
  'dt',
  'em',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'hr',
  'i',
  'img',
  'input',
  'ins',
  'kbd',
  'li',
  'mark',
  'ol',
  'p',
  'pre',
  'q',
  'rp',
  'rt',
  'ruby',
  's',
  'samp',
  'small',
  'span',
  'strong',
  'sub',
  'summary',
  'sup',
  'table',
  'tbody',
  'td',
  'tfoot',
  'th',
  'thead',
  'tr',
  'u',
  'ul',
  'var',
  'wbr',
])

const SSR_VOID_TAGS = new Set(['br', 'hr', 'img', 'input', 'wbr'])

let placeholderCounter = 0

export function escapeHtml(value: string): string {
  return value
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;')
}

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

interface ParsedSsrAttributes {
  attrs: Map<string, string>
  hasMalformedAngle: boolean
}

function parseSsrAttributes(raw: string): ParsedSsrAttributes {
  const attrs = new Map<string, string>()
  let hasMalformedAngle = false
  let i = 0
  const len = raw.length

  while (i < len) {
    while (i < len && /[\s/]/.test(raw[i])) i += 1
    if (i >= len) break

    const nameStart = i
    while (i < len && !/[\s=/>]/.test(raw[i])) {
      if (raw[i] === '<' || raw[i] === '>') {
        hasMalformedAngle = true
      }
      i += 1
    }
    const name = raw.slice(nameStart, i).toLowerCase()
    if (!name) {
      i += 1
      continue
    }

    while (i < len && /\s/.test(raw[i])) i += 1
    let value = ''
    if (i < len && raw[i] === '=') {
      i += 1
      while (i < len && /\s/.test(raw[i])) i += 1
      if (i < len && (raw[i] === '"' || raw[i] === "'")) {
        const quote = raw[i]
        i += 1
        const valueStart = i
        while (i < len && raw[i] !== quote) {
          if (raw[i] === '>' || raw[i] === '<') {
            hasMalformedAngle = true
          }
          i += 1
        }
        value = raw.slice(valueStart, i)
        if (i < len && raw[i] === quote) i += 1
      } else {
        const valueStart = i
        while (i < len && !/\s/.test(raw[i])) {
          if (raw[i] === '>' || raw[i] === '<') {
            hasMalformedAngle = true
          }
          i += 1
        }
        value = raw.slice(valueStart, i)
      }
    }

    if (!attrs.has(name)) {
      attrs.set(name, value)
    }
  }

  return { attrs, hasMalformedAngle }
}

function findTagEnd(html: string, start: number): number {
  let quote: '"' | "'" | null = null
  for (let i = start + 1; i < html.length; i += 1) {
    const ch = html[i]
    if (quote) {
      if (ch === quote) quote = null
      continue
    }
    if (ch === '"' || ch === "'") {
      quote = ch
      continue
    }
    if (ch === '>') {
      return i
    }
  }
  return -1
}

function serializeAllowedSsrOpenTag(
  tag: string,
  attrs: Map<string, string>,
  baseUrl: string | undefined,
  collector: TrustedBlockCollector
): string {
  if (tag === 'input') {
    const type = attrs.get('type')?.toLowerCase()
    const hasDisabled = attrs.has('disabled')
    if (type !== 'checkbox' || !hasDisabled) {
      return ''
    }
    return attrs.has('checked')
      ? '<input type="checkbox" disabled checked>'
      : '<input type="checkbox" disabled>'
  }

  if (tag === 'a') {
    const rawHref = attrs.get('href')
    const resolved =
      rawHref !== undefined ? sanitizeMarkdownHref(rawHref, baseUrl) : null
    const title = attrs.get('title')
    const titleAttr = title ? ` title="${escapeHtml(title)}"` : ''
    if (!resolved) {
      return `<a${titleAttr}>`
    }
    if (resolved.isAnchor) {
      return `<a href="${escapeHtml(resolved.href)}"${titleAttr}>`
    }
    return `<a href="${escapeHtml(resolved.href)}"${titleAttr} target="_blank" rel="noopener noreferrer">`
  }

  if (tag === 'img') {
    const rawSrc = attrs.get('src')
    const safeSrc =
      rawSrc !== undefined ? sanitizeMarkdownImageSrc(rawSrc, baseUrl) : null
    const alt = attrs.get('alt')
    const title = attrs.get('title')
    const imgAttrs: string[] = []
    if (safeSrc) {
      imgAttrs.push(`src="${escapeHtml(safeSrc)}"`)
    }
    if (alt !== undefined) imgAttrs.push(`alt="${escapeHtml(alt)}"`)
    if (title) imgAttrs.push(`title="${escapeHtml(title)}"`)
    return `<img${imgAttrs.length > 0 ? ` ${imgAttrs.join(' ')}` : ''}>`
  }

  const safeAttrs: string[] = []
  const classAttr = attrs.get('class')
  if (classAttr) {
    const tokens = classAttr.split(/\s+/).filter(Boolean)
    if (tag === 'hr' && tokens.includes('markdown-page-break')) {
      safeAttrs.push('class="markdown-page-break"')
    } else if (tag === 'code') {
      const safeClasses = tokens.filter((token) =>
        SAFE_CODE_LANGUAGE_CLASS.test(token)
      )
      if (safeClasses.length > 0) {
        safeAttrs.push(`class="${escapeHtml(safeClasses.join(' '))}"`)
      }
    }
  }

  const trustedToken = attrs.get('data-md-trusted')
  if (trustedToken && isValidTrustedSlot(tag, trustedToken, collector)) {
    safeAttrs.push(`data-md-trusted="${escapeHtml(trustedToken)}"`)
  }

  if (tag === 'td' || tag === 'th') {
    const align = attrs.get('align')
    if (align && /^(?:left|center|right)$/i.test(align)) {
      safeAttrs.push(`align="${align.toLowerCase()}"`)
    }
  }

  const attrString = safeAttrs.length > 0 ? ` ${safeAttrs.join(' ')}` : ''
  return `<${tag}${attrString}>`
}

function sanitizeMarkdownHtmlForSsr(
  parsedHtml: string,
  baseUrl: string | undefined,
  collector: TrustedBlockCollector
): string {
  const out: string[] = []
  const dropStack: string[] = []
  let i = 0
  const len = parsedHtml.length

  while (i < len) {
    const lt = parsedHtml.indexOf('<', i)
    if (lt === -1) {
      if (dropStack.length === 0) {
        out.push(parsedHtml.slice(i))
      }
      break
    }

    if (lt > i && dropStack.length === 0) {
      out.push(parsedHtml.slice(i, lt))
    }

    // HTML comments are always stripped.
    if (parsedHtml.startsWith('<!--', lt)) {
      const commentEnd = parsedHtml.indexOf('-->', lt + 4)
      if (commentEnd === -1) break
      i = commentEnd + 3
      continue
    }

    // Processing instructions / DOCTYPE / CDATA are stripped.
    if (parsedHtml[lt + 1] === '!' || parsedHtml[lt + 1] === '?') {
      const end = parsedHtml.indexOf('>', lt + 2)
      if (end === -1) break
      i = end + 1
      continue
    }

    const gt = findTagEnd(parsedHtml, lt)
    if (gt === -1) {
      if (dropStack.length === 0) {
        out.push(escapeHtml(parsedHtml.slice(lt)))
      }
      break
    }

    const rawInside = parsedHtml.slice(lt + 1, gt)
    i = gt + 1

    const trimmed = rawInside.trim()
    if (!trimmed) continue

    const isClosing = trimmed.startsWith('/')
    const nameMatch = isClosing
      ? /^\/\s*([a-zA-Z][a-zA-Z0-9-]*)/.exec(trimmed)
      : /^([a-zA-Z][a-zA-Z0-9-]*)/.exec(trimmed)

    if (!nameMatch) {
      if (dropStack.length === 0) {
        out.push(escapeHtml(`<${rawInside}>`))
      }
      continue
    }

    const tag = nameMatch[1].toLowerCase()

    if (isClosing) {
      if (dropStack.length > 0) {
        if (dropStack[dropStack.length - 1] === tag) {
          dropStack.pop()
        }
        continue
      }
      if (SSR_ALLOWED_TAGS.has(tag) && !SSR_VOID_TAGS.has(tag)) {
        out.push(`</${tag}>`)
      }
      continue
    }

    const isSelfClosing = trimmed.endsWith('/')
    if (SSR_DROP_SUBTREE_TAGS.has(tag)) {
      if (!isSelfClosing) {
        dropStack.push(tag)
      }
      continue
    }

    if (dropStack.length > 0) {
      continue
    }

    if (!SSR_ALLOWED_TAGS.has(tag)) {
      continue
    }

    const rawAttrs = trimmed
      .slice(nameMatch[0].length, isSelfClosing ? -1 : undefined)
      .trim()
    const { attrs, hasMalformedAngle } = parseSsrAttributes(rawAttrs)
    // Fail-closed: reject tags carrying raw `>` / `<` inside attributes.
    if (hasMalformedAngle) {
      continue
    }

    out.push(serializeAllowedSsrOpenTag(tag, attrs, baseUrl, collector))
  }

  return out.join('')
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

  let output = html
  collector.blocks.forEach((blockHtml, index) => {
    const token = `${collector.nonce}-${index}`
    output = output
      .replace(`<div data-md-trusted="${token}"></div>`, () => blockHtml)
      .replace(`<span data-md-trusted="${token}"></span>`, () => blockHtml)
  })
  return output
}

export function sanitizeParsedMarkdownHtml(
  parsedHtml: string,
  baseUrl: string | undefined,
  collector: TrustedBlockCollector
): string {
  if (!DOMPurify.isSupported) {
    const ssrSanitized = sanitizeMarkdownHtmlForSsr(
      parsedHtml,
      baseUrl,
      collector
    )
    return expandTrustedBlocks(ssrSanitized, collector)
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

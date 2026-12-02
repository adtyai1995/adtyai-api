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
import DOMPurify, { type Config } from 'dompurify'
import { useEffect, useMemo, useRef } from 'react'

import { mentionsRefund } from '@/lib/finance-display'
import { cn } from '@/lib/utils'

export type HtmlContentVariant =
  | 'inline'
  | 'footer'
  | 'isolated'
  | 'subsite-isolated'

interface HtmlContentProps {
  content: string
  className?: string
  variant?: HtmlContentVariant
  allowEmbeds?: boolean
}

const isolatedContentSandbox = 'allow-forms allow-popups allow-presentation'

const isolatedContentBaseStyles = `
  :host {
    display: block;
    width: 100%;
    color: inherit;
    font: inherit;
    contain: layout paint;
    isolation: isolate;
  }

  *,
  *::before,
  *::after {
    box-sizing: border-box;
  }

  img,
  video,
  iframe {
    max-width: 100%;
  }

  iframe {
    border: 0;
  }
`

const baseForbiddenTags = [
  'base',
  'button',
  'embed',
  'form',
  'input',
  'link',
  'meta',
  'object',
  'script',
  'select',
  'textarea',
]

const inlineSanitizeOptions = {
  FORBID_TAGS: baseForbiddenTags,
} satisfies Config

const inlineNoEmbedsSanitizeOptions = {
  FORBID_TAGS: [...baseForbiddenTags, 'iframe'],
} satisfies Config

const isolatedSanitizeOptions = {
  ADD_ATTR: [
    'allowfullscreen',
    'autoplay',
    'class',
    'controls',
    'default',
    'id',
    'kind',
    'label',
    'loading',
    'loop',
    'muted',
    'playsinline',
    'poster',
    'preload',
    'referrerpolicy',
    'rel',
    'srclang',
    'style',
    'target',
  ],
  ADD_TAGS: ['audio', 'iframe', 'picture', 'source', 'style', 'track', 'video'],
  FORBID_ATTR: ['srcdoc'],
  FORBID_TAGS: baseForbiddenTags,
  FORCE_BODY: true,
} satisfies Config

const subsiteIsolatedSanitizeOptions = {
  ...isolatedSanitizeOptions,
  ADD_TAGS: ['audio', 'picture', 'source', 'style', 'track', 'video'],
  FORBID_TAGS: [...baseForbiddenTags, 'iframe'],
} satisfies Config

const CSS_IMPORT_RULE_PATTERN =
  /@import\b(?:[^;"'()]|\([^)]*\)|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*')*(?:;|$)/gi
const CSS_URL_FUNCTION_START_PATTERN =
  /^(url|(?:-(?:webkit|moz|o|ms)-)?image-set|image)\s*\(/i
const CSS_URL_FUNCTION_TEST_PATTERN =
  /(?:^|[^a-zA-Z0-9_-])(?:url|(?:-(?:webkit|moz|o|ms)-)?image-set|image)\s*\(/i
const MAX_CSS_CLEANUP_PASSES = 10

function scanAndStripCssUrlFunctions(css: string): string {
  let out = ''
  let i = 0
  while (i < css.length) {
    const prev = i > 0 ? css[i - 1] : ''
    if (!prev || !/[a-zA-Z0-9_-]/.test(prev)) {
      const match = CSS_URL_FUNCTION_START_PATTERN.exec(css.slice(i))
      if (match) {
        const fnName = (match[1] ?? '').toLowerCase()
        const openParenIdx = i + match[0].length - 1
        let j = openParenIdx + 1
        let depth = 1
        let quote = ''
        while (j < css.length && depth > 0) {
          const ch = css[j]
          if (quote !== '') {
            if (ch === '\\') {
              j += 2
              continue
            }
            if (ch === quote) {
              quote = ''
            }
          } else if (ch === '"' || ch === "'") {
            quote = ch
          } else if (ch === '(') {
            depth += 1
          } else if (ch === ')') {
            depth -= 1
          }
          j += 1
        }
        if (depth === 0) {
          if (fnName === 'url') {
            const inner = css
              .slice(openParenIdx + 1, j - 1)
              .trim()
              .replaceAll(/^["']|["']$/g, '')
              .trim()
            // Only allow intra-document fragment references (e.g. `url(#clip)`).
            if (/^#[a-zA-Z0-9_-]+$/.test(inner)) {
              out += `url(${inner})`
            } else {
              out += 'none'
            }
          } else {
            // Strip every image-set() / -webkit-image-set() / image() call
            // regardless of nested type(...), url(#a), or gradient(...) args.
            out += 'none'
          }
          i = j
          continue
        }
        // Fail closed on unclosed parentheses or quotes: drop up to the next
        // declaration/block delimiter (or end of input).
        let stop = openParenIdx + 1
        while (stop < css.length && css[stop] !== ';' && css[stop] !== '}') {
          stop += 1
        }
        out += 'none'
        i = stop
        continue
      }
    }
    out += css[i]
    i += 1
  }
  return out
}

function stripCssCommentsOutsideStrings(css: string): string {
  // CSS Syntax Level 3: comments only exist outside quoted string tokens and
  // act as token separators (replaced with a single space so adjacent tokens
  // never glue together). Backslash escapes outside strings must not enter
  // string mode, and unescaped newlines terminate CSS string tokens.
  let out = ''
  let quote: '"' | "'" | null = null
  let i = 0
  while (i < css.length) {
    const ch = css[i]
    if (quote !== null) {
      if (ch === '\\' && i + 1 < css.length) {
        out += ch + css[i + 1]
        i += 2
        continue
      }
      if (ch === '\n') {
        quote = null
        out += ch
        i += 1
        continue
      }
      if (ch === quote) {
        quote = null
      }
      out += ch
      i += 1
      continue
    }
    if (ch === '\\' && i + 1 < css.length) {
      out += ch + css[i + 1]
      i += 2
      continue
    }
    if (ch === '"' || ch === "'") {
      quote = ch
      out += ch
      i += 1
      continue
    }
    if (ch === '/' && css[i + 1] === '*') {
      const end = css.indexOf('*/', i + 2)
      out += ' '
      if (end === -1) {
        break
      }
      i = end + 2
      continue
    }
    out += ch
    i += 1
  }
  return out
}

function decodeCssEscapes(css: string): string {
  const normalized = css.replaceAll(/\r\n|\r|\f/g, '\n')
  return stripCssCommentsOutsideStrings(normalized)
    .replaceAll(/\\([0-9a-fA-F]{1,6})[ \t\n]?/g, (_, hex: string) => {
      const code = Number.parseInt(hex, 16)
      return Number.isInteger(code) && code > 0 && code <= 0x10ffff
        ? String.fromCodePoint(code)
        : ''
    })
    .replaceAll(/\\([^\n\r\f0-9a-fA-F])/g, '$1')
}

function escapeStyleRawText(css: string): string {
  // WHATWG HTML §13.3 serializes <style> RAWTEXT without escaping '<', so any
  // literal '<' written into style.textContent (for example after CSS escape
  // decoding of `\3c`) would re-parse as `</style>` or an HTML tag via
  // template.innerHTML -> innerHTML / dangerouslySetInnerHTML. Escaping '<'
  // back to the CSS escape `\3c ` makes RAWTEXT tag breakout impossible while
  // keeping valid CSS child combinators (`>`) intact.
  return css.replaceAll('<', '\\3c ')
}

function stripCssImports(css: string): string {
  let current = css
  for (let pass = 0; pass < MAX_CSS_CLEANUP_PASSES; pass += 1) {
    const withoutDirect = current.replaceAll(CSS_IMPORT_RULE_PATTERN, '')
    const decoded = decodeCssEscapes(withoutDirect)
    if (!/@import\b/i.test(decoded)) {
      return withoutDirect
    }
    const next = decoded.replaceAll(CSS_IMPORT_RULE_PATTERN, '')
    if (next === current) {
      break
    }
    current = next
  }
  return current.replaceAll(/@import\b/gi, '')
}

function stripExternalCssUrls(css: string): string {
  let current = css
  for (let pass = 0; pass < MAX_CSS_CLEANUP_PASSES; pass += 1) {
    const decoded = decodeCssEscapes(current)
    const target = CSS_URL_FUNCTION_TEST_PATTERN.test(decoded)
      ? decoded
      : current
    const next = scanAndStripCssUrlFunctions(target)
    if (next === current) {
      break
    }
    current = next
  }
  // Fail-closed post-loop scrubber: never leave residual image-set/image or
  // non-fragment url() calls behind even if an obfuscation escapes the loop.
  return current
    .replaceAll(
      /(^|[^a-zA-Z0-9_-])(?:(?:-(?:webkit|moz|o|ms)-)?image-set|image)\s*\(/gi,
      '$1none('
    )
    .replaceAll(/(^|[^a-zA-Z0-9_-])url\s*\((?!#[a-zA-Z0-9_-]+\))/gi, '$1none(')
}

function isHttpsUrl(value: string): boolean {
  try {
    return new URL(value.trim()).protocol === 'https:'
  } catch {
    return false
  }
}

function hideRetiredFooterContent(fragment: DocumentFragment) {
  for (const element of fragment.querySelectorAll(
    'a, [title], [alt], [aria-label]'
  )) {
    const labels = ['href', 'title', 'alt', 'aria-label'].map((name) =>
      element.getAttribute(name)
    )
    if (
      labels.some(mentionsRefund) ||
      (element.tagName === 'A' && mentionsRefund(element.textContent))
    ) {
      element.remove()
    }
  }
  // Work from the leaves so an old policy in one column preserves its neighbours.
  const elements = [...fragment.querySelectorAll('*')].reverse()
  for (const parent of [...elements, fragment]) {
    for (let i = parent.childNodes.length - 1; i >= 0; i--) {
      const child = parent.childNodes[i]
      if (
        child.nodeType === Node.TEXT_NODE &&
        mentionsRefund(child.textContent)
      ) {
        child.remove()
      }
    }
    if ('remove' in parent && mentionsRefund(parent.textContent)) {
      parent.remove()
    }
  }
}

function hardenHtmlContent(
  html: string,
  options: {
    isIsolated: boolean
    allowEmbeds: boolean
    disableExternalCssUrls: boolean
    footer?: boolean
  }
): string {
  if (typeof document === 'undefined') {
    return html
  }

  const template = document.createElement('template')
  template.innerHTML = html
  if (options.footer) hideRetiredFooterContent(template.content)

  template.content.querySelectorAll('a[target]').forEach((link) => {
    const target = (link.getAttribute('target') ?? '').trim().toLowerCase()
    if (target === '_self') {
      return
    }
    const rel = new Set(
      link.getAttribute('rel')?.split(/\s+/).filter(Boolean) ?? []
    )
    rel.add('noopener')
    rel.add('noreferrer')
    link.setAttribute('rel', [...rel].join(' '))
  })

  template.content.querySelectorAll('style').forEach((styleNode) => {
    let css = stripCssImports(styleNode.textContent ?? '')
    if (options.disableExternalCssUrls) {
      css = stripExternalCssUrls(css)
    }
    styleNode.textContent = escapeStyleRawText(css)
  })

  if (options.disableExternalCssUrls) {
    template.content.querySelectorAll('[style]').forEach((node) => {
      const rawStyle = node.getAttribute('style') ?? ''
      const sanitizedStyle = stripExternalCssUrls(stripCssImports(rawStyle))
      if (sanitizedStyle.trim()) {
        node.setAttribute('style', sanitizedStyle)
      } else {
        node.removeAttribute('style')
      }
    })
  }

  if (!options.isIsolated || !options.allowEmbeds) {
    template.content.querySelectorAll('iframe, form').forEach((node) => {
      node.remove()
    })
  } else {
    template.content.querySelectorAll('iframe').forEach((frame) => {
      const src = frame.getAttribute('src')?.trim() ?? ''
      if (!src || !isHttpsUrl(src)) {
        frame.remove()
        return
      }
      frame.setAttribute('src', src)
      frame.removeAttribute('srcdoc')
      frame.setAttribute('sandbox', isolatedContentSandbox)
      frame.setAttribute('referrerpolicy', 'no-referrer')

      if (!frame.hasAttribute('loading')) {
        frame.setAttribute('loading', 'lazy')
      }
    })
  }

  return template.innerHTML
}

function sanitizeHtmlContent(
  content: string,
  variant: HtmlContentVariant,
  allowEmbeds?: boolean
): string {
  if (!DOMPurify.isSupported) {
    return ''
  }

  const isIsolated = variant === 'isolated' || variant === 'subsite-isolated'
  const disableExternalCssUrls = variant === 'subsite-isolated'
  const embedsAllowed = variant !== 'subsite-isolated' && allowEmbeds !== false

  if (isIsolated) {
    const html = DOMPurify.sanitize(
      content,
      embedsAllowed ? isolatedSanitizeOptions : subsiteIsolatedSanitizeOptions
    )

    return hardenHtmlContent(html, {
      isIsolated: true,
      allowEmbeds: embedsAllowed,
      disableExternalCssUrls,
    })
  }

  const html = DOMPurify.sanitize(
    content,
    embedsAllowed ? inlineSanitizeOptions : inlineNoEmbedsSanitizeOptions
  )

  return hardenHtmlContent(html, {
    isIsolated: false,
    footer: variant === 'footer',
    allowEmbeds: false,
    disableExternalCssUrls: false,
  })
}

function syncDarkClass(wrapper: HTMLElement): void {
  const isDark = document.documentElement.classList.contains('dark')
  wrapper.classList.toggle('dark', isDark)
}

type HeadStyleNode = HTMLLinkElement | HTMLStyleElement

type ShadowDomState = {
  shadowRoot: ShadowRoot
  baseStyle: HTMLStyleElement
  wrapper: HTMLDivElement
  styleClones: Map<HeadStyleNode, HeadStyleNode>
}

function syncHeadStyles(state: ShadowDomState): void {
  const headStyles = [
    ...document.head.querySelectorAll<HeadStyleNode>(
      'style, link[rel="stylesheet"]'
    ),
  ]
  const headStyleSet = new Set<HeadStyleNode>(headStyles)

  for (const [source, clone] of state.styleClones) {
    if (!headStyleSet.has(source)) {
      clone.remove()
      state.styleClones.delete(source)
    }
  }

  for (const source of headStyles) {
    const existing = state.styleClones.get(source)
    if (existing && existing.parentNode === state.shadowRoot) {
      continue
    }
    const clone = (existing ?? source.cloneNode(true)) as HeadStyleNode
    state.styleClones.set(source, clone)
    state.baseStyle.before(clone)
  }
}

function IsolatedHtmlContent(props: {
  className?: string
  html: string
}): React.ReactElement {
  const containerRef = useRef<HTMLDivElement>(null)
  const shadowStateRef = useRef<ShadowDomState | null>(null)

  useEffect(() => {
    const container = containerRef.current
    if (!container) {
      return
    }

    const shadowRoot =
      container.shadowRoot ?? container.attachShadow({ mode: 'open' })
    const baseStyle = document.createElement('style')
    baseStyle.textContent = isolatedContentBaseStyles

    const wrapper = document.createElement('div')
    syncDarkClass(wrapper)

    shadowRoot.replaceChildren(baseStyle, wrapper)

    const state: ShadowDomState = {
      shadowRoot,
      baseStyle,
      wrapper,
      styleClones: new Map(),
    }
    syncHeadStyles(state)
    shadowStateRef.current = state

    const observer = new MutationObserver(() => syncDarkClass(wrapper))
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class'],
    })

    return () => {
      observer.disconnect()
      shadowStateRef.current = null
    }
  }, [])

  useEffect(() => {
    const state = shadowStateRef.current
    if (!state) {
      return
    }
    syncHeadStyles(state)
    state.wrapper.innerHTML = props.html
  }, [props.html])

  return (
    <div ref={containerRef} className={cn('block w-full', props.className)} />
  )
}

export function HtmlContent(props: HtmlContentProps) {
  const variant = props.variant ?? 'inline'
  const allowEmbeds = props.allowEmbeds
  const html = useMemo(
    () => sanitizeHtmlContent(props.content, variant, allowEmbeds),
    [props.content, variant, allowEmbeds]
  )

  if (variant === 'isolated' || variant === 'subsite-isolated') {
    return <IsolatedHtmlContent className={props.className} html={html} />
  }

  return (
    <div
      className={cn(
        'prose prose-neutral dark:prose-invert max-w-none',
        props.className
      )}
      // eslint-disable-next-line react/no-danger -- html is sanitized above
      dangerouslySetInnerHTML={{ __html: html }}
    />
  )
}

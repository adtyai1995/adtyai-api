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
const CSS_URL_FUNCTION_PATTERN =
  /\b(?:url|image-set)\s*\((?:[^()"']|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*')*\)/gi
const MAX_CSS_CLEANUP_PASSES = 10

function decodeCssEscapes(css: string): string {
  return css
    .replaceAll(/\/\*[\s\S]*?(?:\*\/|$)/g, '')
    .replaceAll(/\\([0-9a-fA-F]{1,6})\s?/g, (_, hex: string) => {
      const code = Number.parseInt(hex, 16)
      return Number.isInteger(code) && code > 0 && code <= 0x10ffff
        ? String.fromCodePoint(code)
        : ''
    })
    .replaceAll(/\\([^\n\r\f0-9a-fA-F])/g, '$1')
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
    const target = /\b(?:url|image-set)\s*\(/i.test(decoded) ? decoded : current
    const next = target.replaceAll(CSS_URL_FUNCTION_PATTERN, (match) => {
      const inner = match
        .slice(match.indexOf('(') + 1, -1)
        .trim()
        .replaceAll(/^["']|["']$/g, '')
        .trim()
      // Only allow intra-document fragment references (e.g. `url(#clip)`).
      if (/^#[a-zA-Z0-9_-]+$/.test(inner)) {
        return `url(${inner})`
      }
      return 'none'
    })
    if (next === current) {
      return next
    }
    current = next
  }
  return current.replaceAll(/\b(?:url|image-set)\s*\(/gi, 'none(')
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
    styleNode.textContent = css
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

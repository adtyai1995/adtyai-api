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
// @vitest-environment jsdom
import DOMPurify from 'dompurify'
import { afterEach, describe, expect, it } from 'vitest'

import { containsMathSyntax } from '../katex-loader'
import {
  katexSanitizeOptions,
  sanitizeInternalVisualHtml,
  sanitizeMarkdownImageSrc,
  sanitizeParsedMarkdownHtml,
  type TrustedBlockCollector,
} from '../sanitize'

function makeCollector(): TrustedBlockCollector {
  return {
    nonce: 'test-nonce',
    idPrefix: 'md-test',
    diagramIndex: 0,
    blocks: [],
    katexRender: null,
  }
}

describe('markdown sanitize and KaTeX detection', () => {
  const originalIsSupported = Object.getOwnPropertyDescriptor(
    DOMPurify,
    'isSupported'
  )

  afterEach(() => {
    if (originalIsSupported) {
      Object.defineProperty(DOMPurify, 'isSupported', originalIsSupported)
    }
  })

  it('validates markdown img[src] against baseUrl and safe image protocols', () => {
    expect(
      sanitizeMarkdownImageSrc('charts/p1.png', 'https://docs.example.com/v1/')
    ).toBe('https://docs.example.com/v1/charts/p1.png')
    expect(sanitizeMarkdownImageSrc('/api/files/logo.png')).toBe(
      '/api/files/logo.png'
    )
    expect(sanitizeMarkdownImageSrc('javascript:alert(1)')).toBeNull()
    expect(
      sanitizeMarkdownImageSrc('data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=')
    ).toBeNull()
    expect(
      sanitizeMarkdownImageSrc('data:image/png;base64,iVBORw0KGgo=')
    ).toBe('data:image/png;base64,iVBORw0KGgo=')
    expect(sanitizeMarkdownImageSrc('file:///etc/passwd')).toBeNull()

    const browserHtml = sanitizeParsedMarkdownHtml(
      '<p><img src="javascript:alert(1)" alt="bad"><img src="img/a.png" alt="ok"></p>',
      'https://cdn.example.com/docs/page',
      makeCollector()
    )
    expect(browserHtml).not.toContain('javascript:')
    expect(browserHtml).toContain('src="https://cdn.example.com/docs/img/a.png"')
  })

  it('hardens SSR fallback by rejecting svg/math, malformed angle attributes, and failing closed on internal visual HTML', () => {
    Object.defineProperty(DOMPurify, 'isSupported', {
      configurable: true,
      get: () => false,
    })

    const ssrHtml = sanitizeParsedMarkdownHtml(
      [
        '<p>Hello</p>',
        '<svg onload="alert(1)"><script>alert(2)</script></svg>',
        '<math><mi>x</mi></math>',
        '<img alt=">" src="https://ok.example.com/a.png" onerror="alert(1)">',
        '<a href="https://example.com" title="safe">Link</a>',
        '<img src="javascript:alert(1)" alt="blocked">',
      ].join(''),
      undefined,
      makeCollector()
    )

    expect(ssrHtml).toContain('<p>Hello</p>')
    expect(ssrHtml).toContain(
      '<a href="https://example.com/" title="safe" target="_blank" rel="noopener noreferrer">Link</a>'
    )
    expect(ssrHtml).not.toContain('<svg')
    expect(ssrHtml).not.toContain('<math')
    expect(ssrHtml).not.toContain('alert(')
    expect(ssrHtml).not.toContain('onerror')
    expect(ssrHtml).not.toContain('javascript:')

    const visualFallback = sanitizeInternalVisualHtml(
      '<svg onload="alert(1)"><path d="M0 0"/></svg>',
      katexSanitizeOptions
    )
    expect(visualFallback).not.toContain('<svg')
    expect(visualFallback).toContain('&lt;svg')
  })

  it('triggers KaTeX only for $$ display math or math/katex/latex fenced blocks', () => {
    expect(containsMathSyntax('The price is $10 per 1M tokens')).toBe(false)
    expect(containsMathSyntax('Range: $0.50 - $2.00 USD')).toBe(false)
    expect(containsMathSyntax('Inline parens \\(x\\) do not trigger')).toBe(false)
    expect(containsMathSyntax('Display math:\n$$\nE = mc^2\n$$')).toBe(true)
    expect(containsMathSyntax('```math\na + b\n```')).toBe(true)
    expect(containsMathSyntax('~~~latex\n\\frac{1}{2}\n~~~')).toBe(true)
    expect(containsMathSyntax('```katex\nx^2\n```')).toBe(true)
  })
})

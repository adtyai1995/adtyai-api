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

import {
  sanitizeMarkdownImageSrc,
  sanitizeParsedMarkdownHtml,
} from '../sanitize'

describe('markdown sanitize', () => {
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
    expect(sanitizeMarkdownImageSrc('data:image/png;base64,iVBORw0KGgo=')).toBe(
      'data:image/png;base64,iVBORw0KGgo='
    )
    expect(sanitizeMarkdownImageSrc('file:///etc/passwd')).toBeNull()

    const browserHtml = sanitizeParsedMarkdownHtml(
      '<p><img src="javascript:alert(1)" alt="bad"><img src="img/a.png" alt="ok"></p>',
      'https://cdn.example.com/docs/page'
    )
    expect(browserHtml).not.toContain('javascript:')
    expect(browserHtml).toContain(
      'src="https://cdn.example.com/docs/img/a.png"'
    )
  })

  it('fails closed by escaping all HTML when DOMPurify is unsupported', () => {
    Object.defineProperty(DOMPurify, 'isSupported', {
      configurable: true,
      get: () => false,
    })

    const fallbackHtml = sanitizeParsedMarkdownHtml(
      '<p>Hello</p><svg onload="alert(1)"><script>alert(2)</script></svg>'
    )

    expect(fallbackHtml).not.toContain('<svg')
    expect(fallbackHtml).not.toContain('<script')
    expect(fallbackHtml).toContain('&lt;p&gt;Hello&lt;/p&gt;')
  })
})

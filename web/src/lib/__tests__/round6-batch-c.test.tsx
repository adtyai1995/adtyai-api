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
import { cleanup, render } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'

import { HtmlContent } from '@/components/html-content'
import { formatTicketShortTime } from '@/features/tickets/ticket-types'

afterEach(() => {
  cleanup()
})

describe('Round 6 Batch C regressions', () => {
  it('blocks <style> CSS-escape RAWTEXT mXSS breakout across subsite-isolated and inline variants', () => {
    const subsitePayload =
      '<style>a{background:url(https://evil.example/x);content:"\\3c/style\\3e\\3cimg src=x onerror=alert(1)\\3e"}</style>'
    const subsite = render(
      <HtmlContent content={subsitePayload} variant='subsite-isolated' />
    )
    const subsiteShadow = subsite.container.firstElementChild?.shadowRoot
    expect(subsiteShadow?.querySelector('img')).toBeNull()
    expect(subsiteShadow?.innerHTML ?? '').not.toContain('evil.example')
    expect(subsiteShadow?.innerHTML ?? '').not.toContain('<img')

    const inlinePayload =
      '<span>ok</span><style>@\\69mport "https://evil.example/a.css";a{content:"\\3c/style\\3e\\3cimg src=x onerror=alert(1)\\3e"}</style>'
    const inline = render(
      <HtmlContent content={inlinePayload} variant='inline' />
    )
    expect(inline.container.querySelector('img')).toBeNull()
    expect(inline.container.innerHTML).not.toContain('<img')
    expect(inline.container.innerHTML).not.toContain('evil.example')
  })

  it('strips CSS comment-glued escaped @import, url(), and image-set() in <style> and inline style', () => {
    const html = [
      '<style>',
      '@\\69mport/* */\\75rl("https://evil.example/a.css");',
      '.a { background:red/* */\\75rl("https://evil.example/b.png"); }',
      '.b { background:red/* */\\69mage-set("https://evil.example/c.png" 1x); }',
      '</style>',
      '<div style=\'background:red/* */\\75rl("https://evil.example/d.png");background-image:red/* */\\69mage-set("https://evil.example/e.png" 1x);\'>safe</div>',
    ].join('\n')

    const { container } = render(
      <HtmlContent content={html} variant='subsite-isolated' />
    )
    const rendered = container.firstElementChild?.shadowRoot?.innerHTML ?? ''
    expect(rendered).not.toContain('evil.example')
    expect(rendered).not.toMatch(/@import/i)
    expect(rendered).not.toMatch(/image-set\s*\(/i)
  })

  it('formats ticket short timestamps in fixed Asia/Shanghai (UTC+8)', () => {
    // 2026-06-01 16:30:00 UTC === 2026-06-02 00:30 CST (+08:00)
    const unixSec = Math.floor(Date.UTC(2026, 5, 1, 16, 30, 0) / 1000)
    expect(formatTicketShortTime(unixSec)).toBe('2026-06-02 00:30')
  })
})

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
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { DateTimePicker } from '@/components/datetime-picker'
import { HtmlContent } from '@/components/html-content'
import { isSecurityBoundaryOptionKey } from '@/features/system-settings/lib/security-boundary-options'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

afterEach(() => {
  cleanup()
})

describe('Round 5 Batch C regressions', () => {
  it('strips nested-parenthesis image-set and external url() CSS calls while preserving #fragment urls', () => {
    const html = [
      '<style>',
      '.a { background-image: image-set(url(#a) 1x, "https://evil.example/track.png" type("image/png")); }',
      '.b { background-image: -webkit-image-set(linear-gradient(red, blue) 1x, url("https://evil.example/g.png") 2x); }',
      '.c { background: \\69 mage-set("https://evil.example/esc.png" type("image/png")); }',
      '.d { background: url("https://evil.example/a(b).png"); clip-path: url(#my-clip); }',
      '.e { background: image-set("https://evil.example/unclosed.png" type("image/png"); color: red; }',
      '</style>',
      '<div id="box" style=\'background-image: image-set("https://evil.example/inline.png" type("image/png")); clip-path: url(#ok_1);\'>hello</div>',
    ].join('\n')

    const { container } = render(
      <HtmlContent content={html} variant='subsite-isolated' />
    )
    const host = container.firstElementChild
    const rendered = host?.shadowRoot?.innerHTML ?? ''

    expect(rendered).not.toContain('evil.example')
    expect(rendered).not.toMatch(/image-set\s*\(/i)
    expect(rendered).toContain('url(#my-clip)')
    expect(rendered).toContain('url(#ok_1)')
  })

  it('classifies billing and financial system options as security-boundary keys', () => {
    for (const key of [
      'GroupRatio',
      'GroupGroupRatio',
      'TopupGroupRatio',
      'adty_group_model_allow',
      'QuotaForNewUser',
      'PreConsumedQuota',
      'Price',
      'USDExchangeRate',
      'MinTopUp',
      'grok.violation_deduction_enabled',
      'grok.violation_deduction_amount',
    ]) {
      expect(isSecurityBoundaryOptionKey(key)).toBe(true)
    }

    expect(isSecurityBoundaryOptionKey('SystemName')).toBe(false)
    expect(isSecurityBoundaryOptionKey('Footer')).toBe(false)
  })

  it('resets DateTimePicker time input back to 00:00:00 when controlled value clears to undefined', () => {
    const initial = new Date(Date.UTC(2026, 5, 1, 17, 5, 9))
    const { rerender } = render(<DateTimePicker value={initial} />)

    const timeInput = screen.getByLabelText('Time') as HTMLInputElement
    expect(timeInput.value).toBe('01:05:09')

    rerender(<DateTimePicker value={undefined} />)
    expect((screen.getByLabelText('Time') as HTMLInputElement).value).toBe(
      '00:00:00'
    )
  })
})

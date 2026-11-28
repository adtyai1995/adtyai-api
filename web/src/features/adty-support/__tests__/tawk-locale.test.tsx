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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { isTawkWidgetSettingsUrl } from '../tawk-locale'
import { TawkWidget } from '../tawk-widget'

const siteDataRef = vi.hoisted(() => ({
  current: { tawk_property_id: '', tawk_widget_id: '' },
}))

vi.mock('@/features/adty-site/api', () => ({
  useAdtySite: () => ({ data: siteDataRef.current }),
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    i18n: { language: 'zh-CN', resolvedLanguage: 'zh-CN' },
  }),
}))

describe('Tawk widget URL validation and on-demand locale hook', () => {
  let originalFetch: typeof window.fetch

  beforeEach(() => {
    originalFetch = window.fetch
  })

  afterEach(() => {
    cleanup()
    window.fetch = originalFetch
    siteDataRef.current = { tawk_property_id: '', tawk_widget_id: '' }
  })

  it('strictly validates https://va.tawk.to/v1/widget-settings URLs', () => {
    expect(
      isTawkWidgetSettingsUrl(
        'https://va.tawk.to/v1/widget-settings?propertyId=abc&widgetId=def'
      )
    ).toBe(true)
    expect(
      isTawkWidgetSettingsUrl('http://va.tawk.to/v1/widget-settings')
    ).toBe(false)
    expect(
      isTawkWidgetSettingsUrl(
        'https://evil.example/proxy?target=https://va.tawk.to/v1/widget-settings'
      )
    ).toBe(false)
    expect(
      isTawkWidgetSettingsUrl('https://va.tawk.to/v2/widget-settings')
    ).toBe(false)
    expect(isTawkWidgetSettingsUrl('/v1/widget-settings')).toBe(false)
  })

  it('only installs the global fetch hook when valid Tawk IDs are configured and cleans it up on unmount', () => {
    const sentinelFetch = vi.fn() as unknown as typeof window.fetch
    window.fetch = sentinelFetch

    siteDataRef.current = { tawk_property_id: '', tawk_widget_id: '' }
    const invalidRender = render(<TawkWidget />)
    expect(window.fetch).toBe(sentinelFetch)
    invalidRender.unmount()

    siteDataRef.current = {
      tawk_property_id: 'prop_123',
      tawk_widget_id: 'widget_456',
    }
    const validRender = render(<TawkWidget />)
    expect(window.fetch).not.toBe(sentinelFetch)
    validRender.unmount()
    expect(window.fetch).toBe(sentinelFetch)
  })
})

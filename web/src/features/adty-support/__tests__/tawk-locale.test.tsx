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

import {
  installTawkSettingsLocaleHook,
  isTawkWidgetSettingsUrl,
  TAWK_LOCALE_EN,
  TAWK_LOCALE_ZH_CN,
} from '../tawk-locale'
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

  it('ref-counts concurrent locale hooks and avoids clobbering third-party fetch wrappers', () => {
    const sentinelFetch = vi.fn() as unknown as typeof window.fetch
    window.fetch = sentinelFetch

    const releaseA = installTawkSettingsLocaleHook(() => TAWK_LOCALE_EN)
    const wrappedFetch = window.fetch
    expect(wrappedFetch).not.toBe(sentinelFetch)

    const releaseB = installTawkSettingsLocaleHook(() => TAWK_LOCALE_ZH_CN)
    expect(window.fetch).toBe(wrappedFetch)

    releaseA()
    expect(window.fetch).toBe(wrappedFetch)
    // Calling releaseA again is a no-op
    releaseA()
    expect(window.fetch).toBe(wrappedFetch)

    releaseB()
    expect(window.fetch).toBe(sentinelFetch)

    // Third-party wrapper installed after our hook must not be clobbered on restore
    const releaseC = installTawkSettingsLocaleHook(() => TAWK_LOCALE_EN)
    const thirdPartyFetch = vi.fn() as unknown as typeof window.fetch
    window.fetch = thirdPartyFetch
    releaseC()
    expect(window.fetch).toBe(thirdPartyFetch)
  })

  it('restores original Tawk_API.onLoad on unmount without stacking wrappers', () => {
    const originalOnLoad = vi.fn()
    window.Tawk_API = { onLoad: originalOnLoad }
    siteDataRef.current = {
      tawk_property_id: 'prop_123',
      tawk_widget_id: 'widget_456',
    }

    const first = render(<TawkWidget />)
    expect(window.Tawk_API.onLoad).not.toBe(originalOnLoad)
    window.Tawk_API.onLoad?.()
    expect(originalOnLoad).toHaveBeenCalledTimes(1)

    first.unmount()
    expect(window.Tawk_API.onLoad).toBe(originalOnLoad)
    delete window.Tawk_API
  })
})

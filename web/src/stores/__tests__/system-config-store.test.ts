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
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { useSystemConfigStore } from '../system-config-store'

describe('fixed USD system currency configuration', () => {
  const initialState = useSystemConfigStore.getState()

  beforeEach(() => {
    useSystemConfigStore.setState(initialState, true)
    localStorage.clear()
  })

  afterEach(() => {
    useSystemConfigStore.setState(initialState, true)
    localStorage.clear()
  })

  it('normalizes an old CNY status update while preserving its real payment exchange rate', () => {
    useSystemConfigStore.getState().setConfig({
      systemName: 'Current site',
      currency: {
        displayInCurrency: false,
        quotaDisplayType: 'CNY',
        quotaPerUnit: 1,
        usdExchangeRate: 7.25,
      },
    })

    expect(useSystemConfigStore.getState().config.systemName).toBe(
      'Current site'
    )
    expect(useSystemConfigStore.getState().config.currency).toEqual({
      displayInCurrency: true,
      quotaDisplayType: 'USD',
      quotaPerUnit: 500000,
      usdExchangeRate: 7.25,
    })
  })

  it('restores legacy persisted CNY preferences as USD without changing branding or the payment rate', async () => {
    localStorage.setItem(
      'system-config-storage',
      JSON.stringify({
        version: 0,
        state: {
          config: {
            ...initialState.config,
            systemName: 'Cached site',
            displayTokenStatEnabled: false,
            currency: {
              displayInCurrency: false,
              quotaDisplayType: 'CNY',
              quotaPerUnit: 1000000,
              usdExchangeRate: 7.25,
            },
          },
          loadedLogoUrl: '/cached-logo.svg',
        },
      })
    )

    await useSystemConfigStore.persist.rehydrate()

    const restored = useSystemConfigStore.getState()
    expect(restored.config.systemName).toBe('Cached site')
    expect(restored.config.displayTokenStatEnabled).toBe(false)
    expect(restored.loadedLogoUrl).toBe('/cached-logo.svg')
    expect(restored.config.currency).toEqual({
      displayInCurrency: true,
      quotaDisplayType: 'USD',
      quotaPerUnit: 500000,
      usdExchangeRate: 7.25,
    })
  })

  it('keeps current defaults when a legacy persisted snapshot only contains part of the currency config', async () => {
    localStorage.setItem(
      'system-config-storage',
      JSON.stringify({
        version: 0,
        state: {
          config: {
            systemName: 'Partial cached site',
            currency: { quotaDisplayType: 'CNY', usdExchangeRate: 7.25 },
          },
        },
      })
    )

    await useSystemConfigStore.persist.rehydrate()

    const restored = useSystemConfigStore.getState()
    expect(restored.config.systemName).toBe('Partial cached site')
    expect(restored.config.logo).toBe(initialState.config.logo)
    expect(restored.config.currency).toEqual({
      displayInCurrency: true,
      quotaDisplayType: 'USD',
      quotaPerUnit: 500000,
      usdExchangeRate: 7.25,
    })
  })
})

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

import { toIntlLocale } from '@/i18n/languages'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  formatBillingCurrencyFromUSD,
  formatCurrencyFromUSD,
  formatQuotaWithCurrency,
  getCurrencyLabel,
  isCurrencyDisplayEnabled,
  parseCurrencyDisplayType,
} from '../currency'

describe('USD display with legacy currency state', () => {
  const initialState = useSystemConfigStore.getState()

  beforeEach(() => {
    useSystemConfigStore.setState({
      config: {
        ...initialState.config,
        currency: {
          displayInCurrency: false,
          quotaDisplayType: 'CNY',
          quotaPerUnit: 1,
          usdExchangeRate: 7.25,
        },
      },
    })
  })

  afterEach(() => {
    useSystemConfigStore.setState(initialState, true)
    localStorage.clear()
  })

  it.each(['en', 'zhCN', 'invalid-language'])(
    'formats prices and quota in USD for %s when legacy state requests CNY',
    (language) => {
      const options = { locale: toIntlLocale(language) }

      expect(formatCurrencyFromUSD(12.5, options)).toBe('$12.5')
      expect(formatBillingCurrencyFromUSD(12.5, options)).toBe('$12.5')
      expect(formatQuotaWithCurrency(6_250_000, options)).toBe('$12.5')
      expect(getCurrencyLabel()).toBe('USD')
      expect(isCurrencyDisplayEnabled()).toBe(true)
    }
  )

  it.each(['CNY', 'CUSTOM', undefined])(
    'normalizes the legacy display value %s to USD even with a CNY fallback',
    (value) => {
      expect(parseCurrencyDisplayType(value, 'CNY')).toBe('USD')
    }
  )

  it('preserves small-price precision and the quota scale without applying the payment rate', () => {
    expect(
      formatBillingCurrencyFromUSD(0.012345, {
        digitsSmall: 6,
        showSymbol: false,
        locale: 'en-US',
      })
    ).toBe('0.012345')
    expect(
      formatQuotaWithCurrency(1, { digitsSmall: 6, locale: 'en-US' })
    ).toBe('$0.000002')
  })
})

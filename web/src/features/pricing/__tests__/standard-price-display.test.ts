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

import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  formatTaskUsageUnitPrice,
  getDynamicPricingSummary,
} from '../lib/dynamic-price'
import {
  formatFixedPrice,
  formatGroupPrice,
  formatPrice,
  formatRequestPrice,
} from '../lib/price'
import type { PricingModel } from '../types'

const tokenModel: PricingModel = {
  id: 1,
  model_name: 'standard-token-model',
  quota_type: 0,
  model_ratio: 2,
  completion_ratio: 3,
  cache_ratio: 0.25,
  enable_groups: ['retail'],
  group_ratio: { retail: 1.5 },
}

describe('standard USD pricing with legacy recharge options', () => {
  const originalConfig = useSystemConfigStore.getState().config

  beforeEach(() => {
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...originalConfig.currency,
        quotaDisplayType: 'USD',
        usdExchangeRate: 7,
      },
    })
  })

  afterEach(() => {
    useSystemConfigStore.getState().setConfig(originalConfig)
    localStorage.clear()
  })

  it('keeps token and group prices at the actual group charge when recharge is requested', () => {
    expect(formatPrice(tokenModel, 'input', 'M', true, 3.5, 7)).toBe('$6')
    expect(
      formatGroupPrice(tokenModel, 'retail', 'output', 'K', true, 3.5, 7, {
        retail: 1.5,
      })
    ).toBe('$0.018')
    expect(formatPrice(tokenModel, 'cache', 'M', false, 3.5, 7)).toBe('$1.5')
  })

  it('keeps request and group detail prices at the actual charge when recharge is requested', () => {
    const requestModel = { ...tokenModel, quota_type: 1, model_price: 0.2 }

    expect(formatRequestPrice(requestModel, true, 3.5, 7)).toBe('$0.3')
    expect(
      formatFixedPrice(requestModel, 'retail', true, 3.5, 7, { retail: 1.5 })
    ).toBe('$0.3')
  })

  it('keeps expression token prices at standard group prices when recharge is requested', () => {
    const summary = getDynamicPricingSummary(
      {
        ...tokenModel,
        billing_mode: 'tiered_expr',
        billing_expr: 'tier("standard", p * 4 + c * 12)',
      },
      {
        tokenUnit: 'M',
        groupRatioMultiplier: 1.5,
        showRechargePrice: true,
        priceRate: 3.5,
        usdExchangeRate: 7,
      }
    )

    expect(
      summary?.entries.find((entry) => entry.field === 'inputPrice')?.formatted
    ).toBe('$6')
    expect(
      summary?.entries.find((entry) => entry.field === 'outputPrice')?.formatted
    ).toBe('$18')
  })

  it('keeps task usage unit prices at standard group prices when recharge is requested', () => {
    expect(
      formatTaskUsageUnitPrice(0.2, {
        tokenUnit: 'M',
        groupRatioMultiplier: 1.5,
        showRechargePrice: true,
        priceRate: 3.5,
        usdExchangeRate: 7,
      })
    ).toBe('$0.3')
  })

  it('preserves zero group prices and missing token prices with legacy recharge options', () => {
    const freeModel = { ...tokenModel, group_ratio: { retail: 0 } }

    expect(formatPrice(freeModel, 'input', 'M', true, 3.5, 7)).toBe('$0')
    expect(formatPrice(tokenModel, 'image', 'M', true, 3.5, 7)).toBe('-')
  })
})

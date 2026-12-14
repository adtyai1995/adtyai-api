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
import { describe, expect, test } from 'vitest'

import { getDynamicPricingSummary } from '@/features/pricing/lib/dynamic-price'
import {
  applyRechargeRate,
  stripTrailingZeros,
} from '@/features/pricing/lib/price'
import type { PricingModel } from '@/features/pricing/types'

import {
  applyPricingDraft,
  pricingOptions,
  pricingRows,
  pricingValuesByModel,
} from '../pricing'
import {
  formatPricingNumber,
  parseJsonRecord,
  parseJsonRecordOrNull,
} from '../pricing-format'

describe('safe JSON parsing in model-pricing (S10-P1-04)', () => {
  test('parseJsonRecord and parseJsonRecordOrNull handle empty, malformed, and non-object inputs safely', () => {
    expect(parseJsonRecord('')).toEqual({})
    expect(parseJsonRecord('   ')).toEqual({})
    expect(parseJsonRecord(undefined)).toEqual({})
    expect(parseJsonRecord('{invalid')).toEqual({})
    expect(parseJsonRecord('[1, 2, 3]')).toEqual({})
    expect(parseJsonRecord('{"gpt-4": 15}')).toEqual({ 'gpt-4': 15 })

    expect(parseJsonRecordOrNull('')).toEqual({})
    expect(parseJsonRecordOrNull('{invalid')).toBeNull()
    expect(parseJsonRecordOrNull('[1,2]')).toBeNull()
    expect(parseJsonRecordOrNull('{"a":1}')).toEqual({ a: 1 })
  })

  test('pricingValuesByModel handles empty strings safely and raises structured error on malformed JSON; pricingRows and applyPricingDraft stay resilient', () => {
    const emptyOptions = pricingOptions({
      ModelPrice: '',
      ModelRatio: '   ',
      CompletionRatio: '',
      BillingMode: '{"gpt-4o":"tiered_expr"}',
      BillingExpr: '{"gpt-4o":"tier(\\"base\\", p * 2 + c * 8)"}',
    })

    expect(() => pricingValuesByModel(emptyOptions)).not.toThrow()
    const rows = pricingRows(emptyOptions)
    expect(rows.find((row) => row.name === 'gpt-4o')?.billingMode).toBe(
      'tiered_expr'
    )

    const corruptedOptions = pricingOptions({
      ModelPrice: '',
      ModelRatio: '{broken-json',
      BillingMode: '{"gpt-4o":"tiered_expr"}',
      BillingExpr: '{"gpt-4o":"tier(\\"base\\", p * 2 + c * 8)"}',
    })
    let thrownError: unknown
    try {
      pricingValuesByModel(corruptedOptions)
    } catch (error) {
      thrownError = error
    }
    expect(thrownError).toBeInstanceOf(Error)
    expect(thrownError).not.toBeInstanceOf(SyntaxError)
    expect(() => pricingRows(corruptedOptions)).not.toThrow()
    expect(() =>
      applyPricingDraft(corruptedOptions, {
        name: 'gpt-4o-mini',
        billingMode: 'per-token',
        ratio: '0.075',
        completionRatio: '4',
      })
    ).not.toThrow()
  })
})

describe('pricing numeric formatting and recharge math (S10-P2-07)', () => {
  test('formatPricingNumber avoids scientific notation for tiny values and preserves precision without snapping to 0', () => {
    expect(formatPricingNumber(1e-7)).toBe('0.0000001')
    expect(formatPricingNumber(5e-10)).toBe('0.0000000005')
    expect(formatPricingNumber(1.25e-12)).toBe('0.00000000000125')
    expect(formatPricingNumber(0.1 + 0.2)).toBe('0.3')
    expect(formatPricingNumber(1e10)).toBe('10000000000')
    expect(formatPricingNumber(0)).toBe('0')
    expect(formatPricingNumber('')).toBe('')
  })

  test('retired recharge conversion preserves standard USD prices for every legacy rate', () => {
    // B34: the approved standard-price-only policy retires recharge conversion.
    expect(applyRechargeRate(10, true, 4, 8)).toBe(10)
    expect(applyRechargeRate(10, false, 4, 8)).toBe(10)
    expect(applyRechargeRate(10, true, 4, 0)).toBe(10)
    expect(applyRechargeRate(10, true, 4, -7)).toBe(10)
    expect(applyRechargeRate(10, true, 4, Number.NaN)).toBe(10)
    expect(applyRechargeRate(10, true, Number.POSITIVE_INFINITY, 7)).toBe(10)
  })

  test('stripTrailingZeros preserves thousands separators and negative signs while normalizing -0', () => {
    expect(stripTrailingZeros('$1,200.50')).toBe('$1,200.5')
    expect(stripTrailingZeros('$1,000.00')).toBe('$1,000')
    expect(stripTrailingZeros('-¥1,234.50')).toBe('-¥1,234.5')
    expect(stripTrailingZeros('-$12.300k')).toBe('-$12.3k')
    expect(stripTrailingZeros('-0.00')).toBe('0')
    expect(stripTrailingZeros('0.0000')).toBe('0')
  })

  test('getDynamicPricingSummary formats token-unit multi-plugin variants using token unit scale', () => {
    const model: PricingModel = {
      id: 1,
      model_name: 'multi-variant-model',
      quota_type: 0,
      model_ratio: 0,
      model_price: 0,
      completion_ratio: 1,
      enable_groups: ['default'],
      supported_endpoint_types: ['openai'],
      billing_mode: 'tiered_expr',
      billing_expr: '',
      billing_plugin_variants: [
        {
          plugin_key: 'p1',
          plugin_name: 'Plugin A',
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", p * 2 + c * 6)',
          billing_usage_schema: {},
        },
        {
          plugin_key: 'p2',
          plugin_name: 'Plugin B',
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", p * 4 + c * 12)',
          billing_usage_schema: {},
        },
      ],
    }

    const summary = getDynamicPricingSummary(model, {
      tokenUnit: 'K',
      groupRatioMultiplier: 1,
      showCurrencySymbol: true,
    })

    expect(summary).not.toBeNull()
    const inputEntry = summary?.entries.find(
      (entry) => entry.field === 'inputPrice'
    )
    expect(inputEntry).toBeDefined()
    expect(inputEntry?.formattedRange ?? inputEntry?.formatted).toContain(
      '$0.002'
    )
    expect(inputEntry?.formattedRange ?? inputEntry?.formatted).toContain(
      '$0.004'
    )
  })
})

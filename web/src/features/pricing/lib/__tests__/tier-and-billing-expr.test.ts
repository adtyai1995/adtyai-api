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
import type { TOptions } from 'i18next'
import { describe, expect, test } from 'vitest'

import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh-console.json'
import { formatBillingCondition } from '@/lib/billing-engine/condition-display'

import {
  buildRequestRuleExpr,
  MATCH_RANGE,
  tryParseRequestRuleExpr,
} from '../billing-expr'
import {
  CACHE_MODE_GENERIC,
  CACHE_MODE_TIMED,
  evalExprLocally,
  generateExprFromVisualConfig,
  normalizeVisualTier,
  tryParseVisualConfig,
} from '../tier-expr'

describe('tier-expr normalization, escaping, and validation (S10-P1-05)', () => {
  test('normalizeVisualTier keeps normalized fields instead of letting raw spread overwrite them', () => {
    const normalized = normalizeVisualTier({
      label: undefined,
      input_unit_cost: '2.5' as unknown as number,
      output_unit_cost: Number.NaN,
      cache_create_1h_unit_cost: '1.25' as unknown as number,
      conditions: 'not-an-array' as unknown as [],
      extra_meta: 'preserved',
    })

    expect(normalized.label).toBe('')
    expect(normalized.input_unit_cost).toBe(2.5)
    expect(normalized.output_unit_cost).toBe(0)
    expect(normalized.cache_create_1h_unit_cost).toBe(1.25)
    expect(normalized.cache_mode).toBe(CACHE_MODE_TIMED)
    expect(normalized.conditions).toEqual([])
    expect(normalized.extra_meta).toBe('preserved')
  })

  test('generateExprFromVisualConfig safely escapes quotes and backslashes in labels and round-trips', () => {
    const expr = generateExprFromVisualConfig({
      tiers: [
        normalizeVisualTier({
          label: 'tier "alpha" \\ high',
          conditions: [{ var: 'p', op: '<=', value: 128000 }],
          input_unit_cost: 2,
          output_unit_cost: 8,
          cache_mode: CACHE_MODE_GENERIC,
        }),
        normalizeVisualTier({
          label: 'fallback "beta"',
          conditions: [],
          input_unit_cost: 4,
          output_unit_cost: 16,
          cache_mode: CACHE_MODE_GENERIC,
        }),
      ],
    })

    expect(expr).toContain('tier("tier \\"alpha\\" \\\\ high", p * 2 + c * 8)')
    expect(expr).toContain('tier("fallback \\"beta\\"", p * 4 + c * 16)')

    const parsed = tryParseVisualConfig(expr)
    expect(parsed).not.toBeNull()
    expect(parsed?.tiers[0]?.label).toBe('tier "alpha" \\ high')
    expect(parsed?.tiers[1]?.label).toBe('fallback "beta"')
  })

  test('generateExprFromVisualConfig clamps negative, NaN, Infinity, or injected fixed_price to 0', () => {
    const invalidPrices = ['-5', 'NaN', 'Infinity', '0) + (999', '']
    for (const fixed_price of invalidPrices) {
      const expr = generateExprFromVisualConfig({
        tiers: [
          normalizeVisualTier({
            label: 'req',
            billing_unit: 'request',
            fixed_price,
            conditions: [],
          }),
        ],
      })
      expect(expr).toBe('tier("req", fixed(0))')
    }

    const validExpr = generateExprFromVisualConfig({
      tiers: [
        normalizeVisualTier({
          label: 'req',
          billing_unit: 'request',
          fixed_price: '0.075',
          conditions: [],
        }),
      ],
    })
    expect(validExpr).toBe('tier("req", fixed(0.075))')
  })
})

describe('billing condition labels on the pricing page', () => {
  const translate = (key: string, options?: TOptions) =>
    key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) =>
      String(options?.[name] ?? '')
    )

  test.each([
    [
      'hour("America/New_York") >= 9 && hour("UTC") < 18',
      '09:00–18:00 (Asia/Shanghai)',
    ],
    ['minute("UTC") == 30', 'Minute: 30 (Asia/Shanghai)'],
    ['weekday("UTC") == 1', 'Mon (Asia/Shanghai)'],
    ['month("UTC") == 12', 'Month: 12 (Asia/Shanghai)'],
    ['day("UTC") == 1', 'Day: 1 (Asia/Shanghai)'],
    ['p >= 1000', 'Input >= 1,000'],
  ])('formats %s as %s', (source, label) => {
    expect(formatBillingCondition(source, translate, 'en')).toBe(label)
  })
})

describe('billing-expr safe string parsing and time-range validation (S10-P1-06)', () => {
  test('provides a Chinese label for the request-rule preset group', () => {
    expect(en.translation).toHaveProperty('Request rule', 'Request rule')
    expect(zh.translation).toHaveProperty('Request rule', '请求规则')
  })

  test('preserves string, number, and boolean request equality literal types', () => {
    for (const literal of ['"5"', '"true"', '5', 'true']) {
      const expr = `(param("service_tier") == ${literal} ? 2 : 1)`
      const groups = tryParseRequestRuleExpr(expr)
      expect(groups).not.toBeNull()
      expect(groups && buildRequestRuleExpr(groups)).toBe(expr)
    }
  })

  test('tryParseRequestRuleExpr safely returns null instead of throwing on malformed string escapes', () => {
    const malformedExprs = [
      '(has(header("x-tag"), "\\xZZ") ? 1.5 : 1)',
      '(param("mode") != nil && has(param("mode"), "\\u12") ? 2 : 1)',
      '(param("mode") == "\\invalid" ? 2 : 1)',
      '(header("x-env") == "unterminated ? 2 : 1)',
    ]

    for (const expr of malformedExprs) {
      expect(() => tryParseRequestRuleExpr(expr)).not.toThrow()
      expect(tryParseRequestRuleExpr(expr)).toBeNull()
    }
  })

  test('tryParseRequestRuleExpr accepts valid daytime (&&) and overnight (||) time ranges', () => {
    const daytime = tryParseRequestRuleExpr(
      '(hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 18 ? 1.2 : 1)'
    )
    expect(daytime).not.toBeNull()
    expect(daytime?.[0]?.conditions[0]).toMatchObject({
      source: 'time',
      timeFunc: 'hour',
      timezone: 'Asia/Shanghai',
      mode: MATCH_RANGE,
      rangeStart: '9',
      rangeEnd: '18',
    })

    const overnight = tryParseRequestRuleExpr(
      '((hour("Asia/Shanghai") >= 22 || hour("Asia/Shanghai") < 6) ? 0.5 : 1)'
    )
    expect(overnight).not.toBeNull()
    expect(overnight?.[0]?.conditions[0]).toMatchObject({
      source: 'time',
      timeFunc: 'hour',
      timezone: 'Asia/Shanghai',
      mode: MATCH_RANGE,
      rangeStart: '22',
      rangeEnd: '6',
    })
  })

  test('tryParseRequestRuleExpr rejects empty (s === e), contradictory operator, and out-of-range time intervals', () => {
    const invalidTimeRules = [
      // sNum === eNum (always false or always true)
      '(hour("UTC") >= 10 && hour("UTC") < 10 ? 0.5 : 1)',
      '((hour("UTC") >= 10 || hour("UTC") < 10) ? 0.5 : 1)',
      // sNum < eNum paired with || (always true)
      '((hour("UTC") >= 9 || hour("UTC") < 18) ? 0.5 : 1)',
      // sNum > eNum paired with && (always false)
      '(hour("UTC") >= 22 && hour("UTC") < 6 ? 0.5 : 1)',
      // Out-of-domain bounds
      '(hour("UTC") >= 0 && hour("UTC") < 25 ? 0.5 : 1)',
      '(hour("UTC") >= -1 || hour("UTC") < 5 ? 0.5 : 1)',
    ]

    for (const expr of invalidTimeRules) {
      expect(tryParseRequestRuleExpr(expr)).toBeNull()
    }
  })
})

describe('local billing expression cost estimation', () => {
  test('prices unpriced Claude cache writes at the input rate, applying the 1h write multiplier', () => {
    const result = evalExprLocally('p * 3 + c * 15 + cr * 0.3', 1_000, 0, {
      cacheReadTokens: 0,
      cacheCreateTokens: 2_000,
      cacheCreate1hTokens: 1_000,
      cacheCreate12hTokens: 0,
      imageTokens: 0,
      imageCacheTokens: 0,
      imageOutputTokens: 0,
      audioInputTokens: 0,
      audioOutputTokens: 0,
    })

    expect(result).toMatchObject({ cost: 13_800, error: null })
  })

  test('keeps explicitly priced Claude 1h cache writes separate from input tokens', () => {
    const result = evalExprLocally(
      'p * 3 + c * 15 + cr * 0.3 + cc1h * 6',
      1_000,
      0,
      {
        cacheReadTokens: 0,
        cacheCreateTokens: 0,
        cacheCreate1hTokens: 1_000,
        cacheCreate12hTokens: 0,
        imageTokens: 0,
        imageCacheTokens: 0,
        imageOutputTokens: 0,
        audioInputTokens: 0,
        audioOutputTokens: 0,
      }
    )

    expect(result).toMatchObject({ cost: 9_000, error: null })
  })
})

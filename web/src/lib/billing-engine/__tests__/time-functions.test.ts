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

import { formatBillingCondition } from '../condition-display'
import { compileBillingExpression } from '../parser'
import {
  evaluateBillingCondition,
  evaluateBillingExpression,
} from '../runtime'
import { readConditionalTaskPricing } from '../task-display'
import { DEFAULT_BILLING_TIMEZONE, TIME_FUNCTIONS } from '../types'
import {
  parseVisualBillingDocument,
  serializeVisualBillingDocument,
} from '../visual'

// 2026-03-15T16:30:00Z:
// - UTC:              2026-03-15 (Sun = 0) 16:30
// - Asia/Shanghai:    2026-03-16 (Mon = 1) 00:30
// - America/New_York: 2026-03-15 (Sun = 0) 12:30 (EDT, UTC-4)
const FIXED_INSTANT = new Date('2026-03-15T16:30:00Z')

describe('billing-engine time functions arity and timezone evaluation (R1-P2-26)', () => {
  test('compiles all five time functions with 0 or 1 string argument', () => {
    for (const fn of TIME_FUNCTIONS) {
      const zeroArg = compileBillingExpression(`${fn}()`)
      expect(zeroArg.status).toBe('ready')
      if (zeroArg.status === 'ready') {
        expect(zeroArg.functions.has(fn)).toBe(true)
      }

      const oneArg = compileBillingExpression(`${fn}("UTC")`)
      expect(oneArg.status).toBe('ready')
      if (oneArg.status === 'ready') {
        expect(oneArg.functions.has(fn)).toBe(true)
      }
    }
  })

  test('rejects non-string 1-arg calls and 2-arg calls for all five time functions', () => {
    for (const fn of TIME_FUNCTIONS) {
      const numericArg = compileBillingExpression(`${fn}(123)`)
      expect(numericArg.status).toBe('invalid')
      if (numericArg.status !== 'ready') {
        expect(numericArg.diagnostic.code).toBe('type')
      }

      const booleanArg = compileBillingExpression(`${fn}(true)`)
      expect(booleanArg.status).toBe('invalid')
      if (booleanArg.status !== 'ready') {
        expect(booleanArg.diagnostic.code).toBe('type')
      }

      const extraArg = compileBillingExpression(
        `${fn}("UTC", "Asia/Shanghai")`
      )
      expect(extraArg.status).toBe('invalid')
      if (extraArg.status !== 'ready') {
        expect(extraArg.diagnostic.code).toBe('type')
      }
    }
  })

  test('evaluates 0-arg time functions using Asia/Shanghai by default', () => {
    const cases: [string, number][] = [
      ['hour()', 0],
      ['minute()', 30],
      ['weekday()', 1],
      ['month()', 3],
      ['day()', 16],
    ]

    for (const [expr, expected] of cases) {
      const result = evaluateBillingExpression(expr, { now: FIXED_INSTANT })
      expect(result.status).toBe('success')
      if (result.status === 'success') {
        expect(result.cost).toBe(expected)
      }
    }
  })

  test('evaluates 0-arg time functions using context.businessTimezone when configured', () => {
    const cases: [string, number][] = [
      ['hour()', 12],
      ['minute()', 30],
      ['weekday()', 0],
      ['month()', 3],
      ['day()', 15],
    ]

    for (const [expr, expected] of cases) {
      const result = evaluateBillingExpression(expr, {
        now: FIXED_INSTANT,
        businessTimezone: 'America/New_York',
      })
      expect(result.status).toBe('success')
      if (result.status === 'success') {
        expect(result.cost).toBe(expected)
      }
    }
  })

  test('evaluates 1-arg time functions in the explicit timezone alongside 0-arg calls', () => {
    const result = evaluateBillingExpression(
      '(hour() == 0 && day() == 16 && hour("UTC") == 16 && day("UTC") == 15 && hour("America/New_York") == 12) ? 2 : 1',
      { now: FIXED_INSTANT }
    )
    expect(result.status).toBe('success')
    if (result.status === 'success') {
      expect(result.cost).toBe(2)
      expect(result.requestRules).toHaveLength(1)
      expect(result.requestRules[0]?.matched).toBe(true)
    }
  })

  test('rejects non-string runtime argument for dynamic 1-arg time call', () => {
    const result = evaluateBillingExpression('hour(param("tz"))', {
      now: FIXED_INSTANT,
      request: { body: { tz: 42 } },
    })
    expect(result.status).toBe('invalid')
    if (result.status !== 'success') {
      expect(result.diagnostic.code).toBe('type')
    }
  })

  test('evaluateBillingCondition supports 0-arg and 1-arg time conditions', () => {
    const zeroArgCompiled = compileBillingExpression('hour() == 0 && day() == 16')
    expect(zeroArgCompiled.status).toBe('ready')
    if (zeroArgCompiled.status === 'ready') {
      expect(
        evaluateBillingCondition(
          zeroArgCompiled,
          zeroArgCompiled.ast,
          FIXED_INSTANT
        )
      ).toBe(true)
      expect(
        evaluateBillingCondition(
          zeroArgCompiled,
          zeroArgCompiled.ast,
          FIXED_INSTANT,
          'UTC'
        )
      ).toBe(false)
    }

    const oneArgCompiled = compileBillingExpression(
      'hour("UTC") == 16 && weekday("UTC") == 0'
    )
    expect(oneArgCompiled.status).toBe('ready')
    if (oneArgCompiled.status === 'ready') {
      expect(
        evaluateBillingCondition(
          oneArgCompiled,
          oneArgCompiled.ast,
          FIXED_INSTANT
        )
      ).toBe(true)
    }
  })

  test('visual, condition-display, and task-display safely handle 0-arg time functions without throwing', () => {
    const translate = (key: string, options?: TOptions) =>
      key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) =>
        String(options?.[name] ?? '')
      )

    expect(
      formatBillingCondition('hour() >= 9 && hour() < 18', translate, 'en')
    ).toBe(`09:00–18:00 (${DEFAULT_BILLING_TIMEZONE})`)

    const visualSource =
      'hour() >= 9 ? tier("peak", p * 2) : tier("off", p * 1)'
    const doc = parseVisualBillingDocument(visualSource)
    expect(doc).not.toBeNull()
    expect(doc?.root.kind).toBe('branch')
    if (doc && doc.root.kind === 'branch') {
      expect(doc.root.condition.kind).toBe('comparison')
      if (doc.root.condition.kind === 'comparison') {
        expect(doc.root.condition.timezone).toBe(DEFAULT_BILLING_TIMEZONE)
      }
      expect(serializeVisualBillingDocument(doc)).toEqual({
        ok: true,
        source: visualSource,
      })

      if (doc.root.condition.kind === 'comparison') {
        const edited = serializeVisualBillingDocument({
          ...doc,
          root: {
            ...doc.root,
            condition: { ...doc.root.condition, timezone: 'UTC' },
          },
        })
        expect(edited).toEqual({
          ok: true,
          source: 'hour("UTC") >= 9 ? tier("peak", p * 2) : tier("off", p * 1)',
        })
      }
    }

    const taskTiers = readConditionalTaskPricing(
      'hour() >= 9 ? tier("peak", u("seconds") * 0.2) : tier("off", u("seconds") * 0.1)',
      { seconds: { type: 'number', unit: 'second' } }
    )
    expect(taskTiers).toEqual([
      {
        label: 'peak',
        conditions: [],
        conditionText: '(hour() >= 9)',
        constant: 0,
        unitPrices: { seconds: 0.2 },
      },
      {
        label: 'off',
        conditions: [],
        conditionText: '!(hour() >= 9)',
        constant: 0,
        unitPrices: { seconds: 0.1 },
      },
    ])
  })
})

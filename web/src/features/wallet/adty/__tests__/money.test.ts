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
import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  creditedUsdAmount,
  formatPaymentAmount,
  formatUsd,
} from '../lib/money'

describe('wallet money fixed-point arithmetic and Intl.NumberFormat caching (P2-27)', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('adds face_usd and bonus_usd with fixed-point precision and safely handles invalid strings', () => {
    expect(
      creditedUsdAmount({
        face_usd: '0.1',
        bonus_usd: '0.2',
      })
    ).toBe('0.30')

    expect(
      creditedUsdAmount({
        face_usd: '10.1234',
        bonus_usd: '0.0066',
      })
    ).toBe('10.13')

    expect(
      creditedUsdAmount({
        face_usd: '12.50',
        bonus_usd: '2.50',
        gift_fulfillment_status: 'pending_review',
      })
    ).toBe('12.50')

    expect(
      creditedUsdAmount({
        face_usd: 'invalid',
        bonus_usd: '',
      })
    ).toBe('0.00')
  })

  it('reuses cached Intl.NumberFormat instances in formatUsd and formatPaymentAmount', () => {
    const spy = vi.spyOn(Intl, 'NumberFormat')

    expect(formatUsd(12.5, 'en-US')).toBe('$12.50')
    expect(formatUsd(99.1, 'en-US')).toBe('$99.10')
    expect(formatUsd(12.5, 'zh-CN')).toBe('$12.50')
    expect(formatPaymentAmount('88.50', 'CNY', 'zh-CN')).toContain('88.50')
    expect(formatPaymentAmount('120.00', 'CNY', 'zh-CN')).toContain('120.00')
    expect(formatPaymentAmount('50.00', 'USDT', 'en-US')).toBe('50.00 USDT')

    // At most 3 unique (locale, options) keys were constructed across 5 Intl calls.
    expect(spy.mock.calls.length).toBeLessThanOrEqual(3)
  })
})

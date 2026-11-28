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
import { describe, expect, it } from 'vitest'

import {
  canConvertCommissionToBalance,
  officialCommissionStateLabel,
  officialCommissionStates,
} from '../member/commission-states'

describe('officialCommissionStates (exact 8-decimal BigInt arithmetic)', () => {
  it('avoids floating-point subtraction drift when 0.3 - 0.1 - 0.2 = 0', () => {
    const states = officialCommissionStates({
      amount_usd: '0.3',
      converted_usd: '0.1',
      withdrawn_usd: '0.2',
    })
    expect(states).toEqual([
      { state: 'converted', amount_usd: '0.1' },
      { state: 'withdrawn_released', amount_usd: '0.2' },
    ])
  })

  it('never emits scientific notation for tiny sub-micro USD balances', () => {
    const states = officialCommissionStates({
      amount_usd: '0.00000015',
      converted_usd: '0.00000005',
      pending_withdrawal_usd: '0.00000009',
    })
    expect(states).toEqual([
      { state: 'on_hold', amount_usd: '0.00000001' },
      { state: 'converted', amount_usd: '0.00000005' },
      { state: 'withdrawal_requested', amount_usd: '0.00000009' },
    ])
    for (const item of states) {
      expect(item.amount_usd).not.toMatch(/[eE]/)
    }
  })

  it('splits on_hold and pending_coverage accurately when withdrawable_usd is explicit', () => {
    const states = officialCommissionStates({
      amount_usd: '10.00',
      clawed_usd: '1.25',
      converted_usd: '2.00',
      converted_clawed_usd: '0.50',
      withdrawn_usd: '1.00',
      pending_withdrawal_usd: '0.75',
      withdrawable_usd: '3.25',
    })
    // live converted = 1.50; uncovered = 10 - 1.25 - 3.25 - 0.75 - 1.50 - 1.00 = 2.25
    expect(states).toEqual([
      { state: 'on_hold', amount_usd: '3.25' },
      { state: 'pending_coverage', amount_usd: '2.25' },
      { state: 'converted', amount_usd: '1.5' },
      { state: 'withdrawal_requested', amount_usd: '0.75' },
      { state: 'withdrawn_released', amount_usd: '1' },
    ])
  })

  it('passes through backend-provided official_states unchanged', () => {
    const backendStates = [{ state: 'not_issued', amount_usd: '5.00' }]
    expect(
      officialCommissionStates({
        amount_usd: '5.00',
        official_states: backendStates,
      })
    ).toBe(backendStates)
  })

  it('maps labels and balance conversion eligibility', () => {
    expect(officialCommissionStateLabel('on_hold')).toBe('On hold')
    expect(officialCommissionStateLabel('custom_state')).toBe('custom_state')
    expect(canConvertCommissionToBalance('available')).toBe(true)
    expect(canConvertCommissionToBalance('pending')).toBe(false)
  })
})

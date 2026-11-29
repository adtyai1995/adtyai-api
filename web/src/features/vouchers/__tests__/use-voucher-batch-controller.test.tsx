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
import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'

import { useVoucherBatchController } from '../hooks/use-voucher-batch-controller'

afterEach(() => {
  cleanup()
})

describe('useVoucherBatchController', () => {
  it('reuses idempotency key for identical signatures and rotates on change', () => {
    const { result } = renderHook(() =>
      useVoucherBatchController({ intentPrefix: 'vch-batch' })
    )

    let k1 = ''
    let k2 = ''
    let k3 = ''
    act(() => {
      k1 = result.current.resolveIntentKey('main_user:0:10:2:promo')
      k2 = result.current.resolveIntentKey('main_user:0:10:2:promo')
      k3 = result.current.resolveIntentKey('main_user:0:20:2:promo')
    })

    expect(k1).toMatch(/^vch-batch-/)
    expect(k2).toBe(k1)
    expect(k3).not.toBe(k1)
  })

  it('tracks replayed batches in reconciled state and resets form on fresh issue', () => {
    const { result } = renderHook(() => useVoucherBatchController())

    act(() => {
      result.current.setAmount('25')
      result.current.setCountRaw('2')
      result.current.setReason('Offline deposit')
    })
    expect(result.current.summary.valid).toBe(true)
    expect(result.current.summary.count).toBe(2)

    act(() => {
      const replay = result.current.handleBatchIssued(
        {
          replayed: true,
          batch_no: 'B-REPLAY-1',
          id: 99,
          code: '',
          code_tail: '0001',
          quota: 12_500_000,
          count: 2,
          amount_usd: '25',
          purpose: 'main_user',
          status: 'active',
        },
        { fallbackReason: 'Offline deposit', requestedCount: 2 }
      )
      expect(replay.kind).toBe('replayed')
    })

    expect(result.current.reconciled?.batch_no).toBe('B-REPLAY-1')
    expect(result.current.amount).toBe('25')

    act(() => {
      result.current.prepareReplacement()
    })
    expect(result.current.reconciled).toBeNull()

    act(() => {
      const fresh = result.current.handleBatchIssued(
        {
          replayed: false,
          batch_no: 'B-FRESH-2',
          id: 101,
          code: 'VCH-PLAIN-001',
          code_tail: '0001',
          quota: 12_500_000,
          count: 1,
          amount_usd: '25',
          purpose: 'main_user',
          status: 'active',
          items: [
            {
              id: 101,
              code: 'VCH-PLAIN-001',
              code_tail: '0001',
              purpose: 'main_user',
              quota: 12_500_000,
              amount_usd: '25.00',
            },
          ],
        },
        { fallbackReason: 'Offline deposit', requestedCount: 1 }
      )
      expect(fresh.kind).toBe('issued')
    })

    expect(result.current.amount).toBe('')
    expect(result.current.countRaw).toBe('1')
    expect(result.current.reason).toBe('')
    expect(result.current.resultOpen).toBe(true)
    expect(result.current.batchResult?.batch_no).toBe('B-FRESH-2')
  })
})

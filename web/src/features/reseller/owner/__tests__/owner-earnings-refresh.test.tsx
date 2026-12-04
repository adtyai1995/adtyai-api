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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { getOwnerEarnings } from '../api'
import { useOwnerEarnings } from '../hooks/use-owner-earnings'
import type { OwnerEarnings } from '../types'

vi.mock('../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api')>()),
  getOwnerEarnings: vi.fn(),
}))

function earnings(nextUnlock: number): OwnerEarnings {
  return {
    balances: {
      pending_usd: '0',
      maturing_usd: nextUnlock ? '5' : '0',
      next_unlock_at: nextUnlock,
      skipped_usd: '0',
      available_usd: nextUnlock ? '0' : '5',
      frozen_usd: '0',
      withdrawn_usd: '0',
    },
    page: { items: [], total: 0, page: 1, page_size: 20 },
  }
}

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.clearAllMocks()
})

it.each([
  {
    when: 'the unlock is five seconds away',
    unlock: 1_700_000_005,
    delay: 5_000,
  },
  { when: 'the unlock is overdue', unlock: 1_699_999_998, delay: 30_000 },
  {
    when: 'the device clock is years behind',
    unlock: 1_800_000_000,
    delay: 30_000,
  },
])(
  'refreshes cached earnings after $delay ms when $when and stops after release',
  async ({ unlock, delay }) => {
    vi.useFakeTimers({ now: 1_700_000_000_000 })
    vi.mocked(getOwnerEarnings)
      .mockResolvedValueOnce(earnings(unlock))
      .mockResolvedValue(earnings(0))
    const client = new QueryClient({
      defaultOptions: { queries: { gcTime: Infinity, staleTime: 10_000 } },
    })
    const mount = () =>
      renderHook(() => useOwnerEarnings(), {
        wrapper: ({ children }) => (
          <QueryClientProvider client={client}>{children}</QueryClientProvider>
        ),
      })

    const firstVisit = mount()
    await act(() => vi.advanceTimersByTimeAsync(0))
    firstVisit.unmount()
    mount()
    await act(() => vi.advanceTimersByTimeAsync(delay - 1))
    expect(getOwnerEarnings).toHaveBeenCalledTimes(1)
    await act(() => vi.advanceTimersByTimeAsync(1))
    expect(getOwnerEarnings).toHaveBeenCalledTimes(2)
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    expect(getOwnerEarnings).toHaveBeenCalledTimes(2)
  }
)

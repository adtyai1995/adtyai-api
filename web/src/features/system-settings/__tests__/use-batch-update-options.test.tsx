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
import type { ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { useBatchUpdateOptions } from '../hooks/use-update-option'

const { updateSystemOptionMock, toastSuccessMock, handleServerErrorMock } =
  vi.hoisted(() => ({
    updateSystemOptionMock: vi.fn(),
    toastSuccessMock: vi.fn(),
    handleServerErrorMock: vi.fn(),
  }))

vi.mock('../api', () => ({
  updateSystemOption: (...args: unknown[]) => updateSystemOptionMock(...args),
}))

vi.mock('sonner', () => ({
  toast: {
    success: (...args: unknown[]) => toastSuccessMock(...args),
    error: vi.fn(),
  },
}))

vi.mock('@/lib/handle-server-error', () => ({
  handleServerError: (...args: unknown[]) => handleServerErrorMock(...args),
}))

function createWrapper() {
  const queryClient = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
  return function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    )
  }
}

describe('useBatchUpdateOptions', () => {
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('emits only a single success toast after updating multiple keys', async () => {
    updateSystemOptionMock.mockResolvedValue({ success: true, message: '' })

    const { result } = renderHook(() => useBatchUpdateOptions(), {
      wrapper: createWrapper(),
    })

    const savedOrder: string[] = []
    let outcome:
      | Awaited<ReturnType<typeof result.current.updateBatch>>
      | undefined
    await act(async () => {
      outcome = await result.current.updateBatch(
        [
          { key: 'KeyA', value: '1' },
          { key: 'KeyB', value: true },
          { key: 'KeyC', value: 42 },
        ],
        {
          onItemSaved: (entry) => savedOrder.push(entry.key),
        }
      )
    })

    expect(outcome).toEqual({
      succeeded: true,
      savedKeys: ['KeyA', 'KeyB', 'KeyC'],
    })
    expect(savedOrder).toEqual(['KeyA', 'KeyB', 'KeyC'])
    expect(updateSystemOptionMock).toHaveBeenCalledTimes(3)
    expect(toastSuccessMock).toHaveBeenCalledTimes(1)
    expect(handleServerErrorMock).not.toHaveBeenCalled()
  })

  it('stops on first error, preserves partial progress, and handles error centrally', async () => {
    updateSystemOptionMock
      .mockResolvedValueOnce({ success: true, message: '' })
      .mockResolvedValueOnce({ success: false, message: 'boom' })

    const { result } = renderHook(() => useBatchUpdateOptions(), {
      wrapper: createWrapper(),
    })

    let outcome:
      | Awaited<ReturnType<typeof result.current.updateBatch>>
      | undefined
    await act(async () => {
      outcome = await result.current.updateBatch([
        { key: 'KeyA', value: '1' },
        { key: 'KeyB', value: 'bad' },
        { key: 'KeyC', value: '3' },
      ])
    })

    expect(outcome?.succeeded).toBe(false)
    expect(outcome?.savedKeys).toEqual(['KeyA'])
    expect(outcome?.failedKey).toBe('KeyB')
    expect(updateSystemOptionMock).toHaveBeenCalledTimes(2)
    expect(toastSuccessMock).not.toHaveBeenCalled()
    expect(handleServerErrorMock).toHaveBeenCalledTimes(1)
  })
})

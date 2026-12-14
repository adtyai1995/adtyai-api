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
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, expect, it, onTestFinished, vi } from 'vitest'

import { api } from '@/lib/api'

import { useSystemOptions } from '../hooks/use-system-options'
import { useUpdateOption } from '../hooks/use-update-option'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

function wrapper() {
  const client = new QueryClient()
  onTestFinished(() => client.clear())
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={client}>{children}</QueryClientProvider>
  }
}

it('aborts the system options GET when the last reader unmounts', () => {
  const get = vi.spyOn(api, 'get').mockReturnValue(new Promise(() => {}))
  const { unmount } = renderHook(useSystemOptions, { wrapper: wrapper() })
  expect(get.mock.calls[0][0]).toBe('/api/option/')
  const signal = get.mock.calls[0][1]?.signal
  expect(signal?.aborted).toBe(false)
  unmount()
  expect(signal?.aborted).toBe(true)
})

it('aborts an older options refresh before publishing a successful update', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: { success: true, data: [{ key: 'SystemName', value: 'old' }] },
    })
    .mockReturnValueOnce(new Promise(() => {}))
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
  const { result } = renderHook(
    () => ({
      options: useSystemOptions(),
      update: useUpdateOption({ silent: true }),
    }),
    { wrapper: wrapper() }
  )
  await waitFor(() => expect(result.current.options.isSuccess).toBe(true))
  act(() => {
    void result.current.options.refetch()
  })
  const signal = get.mock.calls[1][1]?.signal
  expect(signal?.aborted).toBe(false)
  await act(async () => {
    await result.current.update.mutateAsync({ key: 'SystemName', value: 'new' })
  })
  expect(signal?.aborted).toBe(true)
  await waitFor(() =>
    expect(result.current.options.data?.data).toEqual([
      { key: 'SystemName', value: 'new' },
    ])
  )
})

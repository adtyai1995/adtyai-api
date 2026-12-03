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
import { QueryClientProvider } from '@tanstack/react-query'
import { cleanup, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { useNotifications } from '@/hooks/use-notifications'
import { useAuthStore } from '@/stores/auth-store'

import { createAppQueryClient } from '../query-client'

const { handleServerErrorMock, getNotificationInboxMock } = vi.hoisted(() => ({
  handleServerErrorMock: vi.fn(),
  getNotificationInboxMock: vi.fn(),
}))

vi.mock('../handle-server-error', () => ({
  handleServerError: (...args: unknown[]) => handleServerErrorMock(...args),
}))

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  return {
    ...actual,
    getNotice: vi.fn(async () => ({ success: true, data: 'Public notice' })),
    getNotificationInbox: (...args: unknown[]) =>
      getNotificationInboxMock(...args),
  }
})

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: null, loading: false }),
}))

describe('createAppQueryClient HTTP 500 and errorToast policy (P1-20)', () => {
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
    useAuthStore.setState((state) => ({
      auth: { ...state.auth, user: null },
    }))
  })

  it('does not redirect to /500 on ordinary query 500 failures', async () => {
    const onInternalServerError = vi.fn()
    const queryClient = createAppQueryClient(onInternalServerError)

    await expect(
      queryClient.fetchQuery({
        queryKey: ['ordinary-500'],
        queryFn: async () => {
          throw { response: { status: 500, data: { message: 'boom' } } }
        },
        retry: false,
      })
    ).rejects.toBeTruthy()

    expect(onInternalServerError).not.toHaveBeenCalled()
    expect(handleServerErrorMock).toHaveBeenCalledTimes(1)
  })

  it('redirects to /500 only when query.meta.redirectOn500 === true', async () => {
    const onInternalServerError = vi.fn()
    const queryClient = createAppQueryClient(onInternalServerError)

    await expect(
      queryClient.fetchQuery({
        queryKey: ['explicit-redirect-500'],
        queryFn: async () => {
          throw { response: { status: 500, data: { message: 'fatal' } } }
        },
        meta: { redirectOn500: true },
        retry: false,
      })
    ).rejects.toBeTruthy()

    expect(onInternalServerError).toHaveBeenCalledTimes(1)
  })

  it('disables the inbox for an archived-only owner', () => {
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        user: {
          id: 42,
          role: 1,
          adty_archived_site_owner: true,
        } as never,
      },
    }))
    const client = createAppQueryClient(vi.fn())
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    )
    const { result } = renderHook(() => useNotifications(), { wrapper })
    expect(result.current.available).toBe(false)
    expect(getNotificationInboxMock).not.toHaveBeenCalled()
  })

  it('keeps public notices available to guests', async () => {
    const client = createAppQueryClient(vi.fn())
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    )
    const { result } = renderHook(() => useNotifications(), { wrapper })
    await waitFor(() => expect(result.current.notice).toBe('Public notice'))
    expect(result.current.available).toBe(true)
    expect(getNotificationInboxMock).not.toHaveBeenCalled()
  })

  it('suppresses toast and /500 redirect for useNotifications background polling errors', async () => {
    const onInternalServerError = vi.fn()
    const queryClient = createAppQueryClient(onInternalServerError)
    getNotificationInboxMock.mockRejectedValueOnce({
      response: { status: 500, data: { message: 'transient' } },
    })

    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        user: { id: 42, username: 'tester', role: 1 } as never,
      },
    }))

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    )

    const { result } = renderHook(() => useNotifications(), { wrapper })

    await waitFor(() => {
      expect(result.current.error).toBeTruthy()
    })

    expect(handleServerErrorMock).not.toHaveBeenCalled()
    expect(onInternalServerError).not.toHaveBeenCalled()
  })
})

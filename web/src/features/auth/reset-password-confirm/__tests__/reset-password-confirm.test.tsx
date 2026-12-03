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
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useStatus } from '@/hooks/use-status'
import { useAuthStore } from '@/stores/auth-store'

import { ResetPasswordConfirm } from '../index'

vi.mock('@/hooks/use-status', () => ({
  useStatus: vi.fn(() => ({ status: {} })),
}))

vi.mock('@/components/turnstile', () => ({
  Turnstile: ({ onVerify }: { onVerify: (token: string) => void }) => (
    <button type='button' onClick={() => onVerify('verified-token')}>
      Verify
    </button>
  ),
}))

const { apiPostMock, navigateMock, toastSuccessMock, toastErrorMock } =
  vi.hoisted(() => ({
    apiPostMock: vi.fn(),
    navigateMock: vi.fn(),
    toastSuccessMock: vi.fn(),
    toastErrorMock: vi.fn(),
  }))

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigateMock,
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

vi.mock('sonner', () => ({
  toast: {
    success: toastSuccessMock,
    error: toastErrorMock,
  },
}))

vi.mock('@/lib/api', () => ({
  api: {
    post: apiPostMock,
  },
}))

vi.mock('../../auth-layout', () => ({
  AuthLayout: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}))

function seedActiveSession(email: string, username: string, sid: string) {
  useAuthStore.getState().auth.setBundle({
    access_token: 'tok-active',
    token_type: 'Bearer',
    access_expires_at: Math.floor(Date.now() / 1000) + 900,
    user: {
      id: 42,
      username,
      email,
      role: 1,
    },
    session: {
      sid,
      current: true,
      login_method: 'password',
      ip: '127.0.0.1',
      user_agent: 'vitest',
      created_at: 1700000000,
      last_active_at: 1700000000,
      expires_at: 1800000000,
    },
  })
}

describe('ResetPasswordConfirm (R8-P2-03)', () => {
  beforeEach(() => {
    apiPostMock.mockReset()
    navigateMock.mockReset()
    toastSuccessMock.mockReset()
    toastErrorMock.mockReset()
    useAuthStore.getState().auth.reset('complete')
  })

  afterEach(() => {
    cleanup()
    vi.mocked(useStatus).mockReset()
    useAuthStore.getState().auth.reset('complete')
  })

  it('requires a fresh challenge token for each protected submission', async () => {
    vi.mocked(useStatus).mockReturnValue({
      status: { turnstile_check: true, turnstile_site_key: 'site-key' },
    } as ReturnType<typeof useStatus>)
    apiPostMock.mockResolvedValue({
      data: { success: false, message: 'retry' },
    })
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ResetPasswordConfirm email='alice@example.com' token='reset-link' />
      </QueryClientProvider>
    )
    fireEvent.change(screen.getByLabelText('New password'), {
      target: { value: 'NewStrongPass123!' },
    })
    const submit = screen.getByRole('button', {
      name: 'auth.resetPasswordConfirm.confirm',
    })
    expect((submit as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
    fireEvent.click(submit)
    await waitFor(() =>
      expect(apiPostMock).toHaveBeenCalledWith(
        '/api/user/reset',
        expect.objectContaining({ token: 'reset-link' }),
        expect.objectContaining({ params: { turnstile: 'verified-token' } })
      )
    )
    await waitFor(() =>
      expect((submit as HTMLButtonElement).disabled).toBe(true)
    )
  })

  it('clears matching client auth state, query cache, and refresh cookie on reset success', async () => {
    seedActiveSession('alice@example.com', 'alice', 'sid-alice-1')
    apiPostMock.mockImplementation((url: string) => {
      if (url === '/api/user/reset') {
        return Promise.resolve({ data: { success: true, message: '' } })
      }
      if (url === '/api/user/auth/logout') {
        return Promise.resolve({ data: { success: true, message: '' } })
      }
      return Promise.reject(new Error(`unexpected url ${url}`))
    })

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    queryClient.setQueryData(['user', 'self'], { id: 42, username: 'alice' })

    render(
      <QueryClientProvider client={queryClient}>
        <ResetPasswordConfirm
          email='ALICE@example.com'
          token='reset-token-1'
          username='alice'
        />
      </QueryClientProvider>
    )

    fireEvent.change(screen.getByLabelText('New password'), {
      target: { value: 'NewStrongPass123!' },
    })
    fireEvent.click(
      screen.getByRole('button', { name: 'auth.resetPasswordConfirm.confirm' })
    )

    await waitFor(() => {
      expect(useAuthStore.getState().auth.user).toBeNull()
    })
    expect(useAuthStore.getState().auth.accessToken).toBeNull()
    expect(useAuthStore.getState().auth.session).toBeNull()
    expect(queryClient.getQueryData(['user', 'self'])).toBeUndefined()
    expect(apiPostMock).toHaveBeenCalledWith(
      '/api/user/auth/logout',
      undefined,
      expect.objectContaining({
        headers: { 'X-Auth-Session': 'sid-alice-1' },
        skipAuthRefresh: true,
        skipBusinessError: true,
        skipErrorHandler: true,
      })
    )
  })

  it('keeps an unrelated signed-in user session intact when resetting a different account', async () => {
    seedActiveSession('alice@example.com', 'alice', 'sid-alice-2')
    apiPostMock.mockResolvedValue({ data: { success: true, message: '' } })

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    queryClient.setQueryData(['user', 'self'], { id: 42, username: 'alice' })

    render(
      <QueryClientProvider client={queryClient}>
        <ResetPasswordConfirm
          email='bob@example.com'
          token='reset-token-2'
          username='bob'
        />
      </QueryClientProvider>
    )

    fireEvent.change(screen.getByLabelText('New password'), {
      target: { value: 'NewStrongPass456!' },
    })
    fireEvent.click(
      screen.getByRole('button', { name: 'auth.resetPasswordConfirm.confirm' })
    )

    await waitFor(() => {
      expect(toastSuccessMock).toHaveBeenCalled()
    })
    expect(useAuthStore.getState().auth.user?.username).toBe('alice')
    expect(useAuthStore.getState().auth.session?.sid).toBe('sid-alice-2')
    expect(queryClient.getQueryData(['user', 'self'])).toEqual({
      id: 42,
      username: 'alice',
    })
    expect(apiPostMock).not.toHaveBeenCalledWith(
      '/api/user/auth/logout',
      expect.anything(),
      expect.anything()
    )
  })

  it('keeps active session when a different migrated username shares the same email (R9-P1-09)', async () => {
    seedActiveSession('shared@example.com', 'alice', 'sid-alice-shared')
    apiPostMock.mockResolvedValue({ data: { success: true, message: '' } })

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    queryClient.setQueryData(['user', 'self'], { id: 42, username: 'alice' })

    render(
      <QueryClientProvider client={queryClient}>
        <ResetPasswordConfirm
          email='shared@example.com'
          token='reset-token-shared'
          username='bob'
        />
      </QueryClientProvider>
    )

    fireEvent.change(screen.getByLabelText('New password'), {
      target: { value: 'NewStrongPass789!' },
    })
    fireEvent.click(
      screen.getByRole('button', { name: 'auth.resetPasswordConfirm.confirm' })
    )

    await waitFor(() => {
      expect(toastSuccessMock).toHaveBeenCalled()
    })
    expect(useAuthStore.getState().auth.user?.username).toBe('alice')
    expect(useAuthStore.getState().auth.session?.sid).toBe('sid-alice-shared')
    expect(apiPostMock).not.toHaveBeenCalledWith(
      '/api/user/auth/logout',
      expect.anything(),
      expect.anything()
    )
  })

  it('keeps active session for an unrelated account without email when reset link omits username (R9-P1-09)', async () => {
    seedActiveSession('', 'oauth_user', 'sid-oauth-1')
    apiPostMock.mockResolvedValue({ data: { success: true, message: '' } })

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    render(
      <QueryClientProvider client={queryClient}>
        <ResetPasswordConfirm
          email='other@example.com'
          token='reset-token-no-user'
        />
      </QueryClientProvider>
    )

    fireEvent.change(screen.getByLabelText('New password'), {
      target: { value: 'NewStrongPass000!' },
    })
    fireEvent.click(
      screen.getByRole('button', { name: 'auth.resetPasswordConfirm.confirm' })
    )

    await waitFor(() => {
      expect(toastSuccessMock).toHaveBeenCalled()
    })
    expect(useAuthStore.getState().auth.user?.username).toBe('oauth_user')
    expect(useAuthStore.getState().auth.session?.sid).toBe('sid-oauth-1')
    expect(apiPostMock).not.toHaveBeenCalledWith(
      '/api/user/auth/logout',
      expect.anything(),
      expect.anything()
    )
  })
})

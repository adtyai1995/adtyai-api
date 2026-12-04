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
  within,
} from '@testing-library/react'
import type { ReactNode } from 'react'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  getLoginSessions,
  revokeLoginSession,
  revokeOtherLoginSessions,
} from '@/features/profile/api'
import { clearAuthenticatedClientState } from '@/lib/api'
import type { LoginSession } from '@/stores/auth-store'

import { StaffWorkspace } from '..'
import { getStaffSelf } from '../api'

const navigateMock = vi.hoisted(() => vi.fn())

vi.mock('@tanstack/react-router', async () => {
  const actual = await vi.importActual<typeof import('@tanstack/react-router')>(
    '@tanstack/react-router'
  )
  return { ...actual, useNavigate: () => navigateMock }
})

vi.mock('@/lib/api', () => ({
  api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), delete: vi.fn() },
  clearAuthenticatedClientState: vi.fn(),
}))

vi.mock('@/stores/auth-store', () => {
  const state = { auth: { user: { id: 7, role: 1 } } }
  const useAuthStore = Object.assign(
    (selector: (s: typeof state) => unknown) => selector(state),
    { getState: () => state }
  )
  return { useAuthStore }
})

vi.mock('@/features/profile/api', () => ({
  getLoginSessions: vi.fn(),
  revokeLoginSession: vi.fn(),
  revokeOtherLoginSessions: vi.fn(),
}))

vi.mock('../api', () => ({
  STAFF_PAGE_SIZE: 20,
  getStaffSelf: vi.fn(),
  getStaffCustomers: vi.fn(),
}))

vi.mock('@/features/tickets/ticket-center', () => ({
  TicketCenter: () => null,
}))

vi.mock('@/components/layout', () => {
  function SectionPageLayout(props: { children: ReactNode }) {
    return <main>{props.children}</main>
  }
  function Title(props: { children: ReactNode }) {
    return <h2>{props.children}</h2>
  }
  function Content(props: { children: ReactNode }) {
    return <div>{props.children}</div>
  }
  return {
    SectionPageLayout: Object.assign(SectionPageLayout, { Title, Content }),
  }
})

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, string | number>) => {
      if (!params) return key
      return Object.entries(params).reduce(
        (acc, [k, v]) => acc.replaceAll(`{{${k}}}`, String(v)),
        key
      )
    },
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

const CURRENT_SESSION: LoginSession = {
  sid: 'sid-current',
  current: true,
  login_method: 'password',
  ip: '10.0.0.1',
  user_agent: 'Mozilla/5.0 (Windows NT 10.0) Chrome/120.0 Safari/537.36',
  created_at: 1781678000,
  last_active_at: 1781678100,
  expires_at: 1784270000,
}

const OTHER_SESSION: LoginSession = {
  sid: 'sid-other',
  current: false,
  login_method: 'password',
  ip: '203.0.113.9',
  user_agent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0) Safari/604.1',
  created_at: 1781670000,
  last_active_at: 1781671000,
  expires_at: 1784260000,
}

function mockSessions(sessions: LoginSession[]) {
  vi.mocked(getLoginSessions).mockResolvedValue({
    success: true,
    message: '',
    data: sessions,
  })
}

function renderWorkspace() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <StaffWorkspace />
    </QueryClientProvider>
  )
}

describe('StaffWorkspace login sessions card', () => {
  beforeEach(() => {
    vi.mocked(getStaffSelf).mockResolvedValue({
      site_name: 'Demo Site',
      staff: {
        id: 1,
        user_id: 7,
        site_id: 3,
        username: 'agent',
        display_name: 'agent',
        role: 'support',
        permissions: [],
        status: 'enabled',
        version: 1,
      },
    })
  })

  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('lists login sessions and marks this device when the workspace opens', async () => {
    mockSessions([CURRENT_SESSION, OTHER_SESSION])

    renderWorkspace()

    expect(await screen.findByText('Login sessions')).toBeTruthy()
    expect(await screen.findByText('Chrome · Windows')).toBeTruthy()
    expect(screen.getByText('Safari · iOS')).toBeTruthy()
    expect(screen.getAllByText('Current')).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'Sign out' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Revoke' })).toBeTruthy()
  })

  it('revokes the chosen session when the staff member confirms the dialog', async () => {
    mockSessions([CURRENT_SESSION, OTHER_SESSION])
    vi.mocked(revokeLoginSession).mockResolvedValue({
      success: true,
      message: '',
    })

    renderWorkspace()

    fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }))
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }))

    await waitFor(() =>
      expect(revokeLoginSession).toHaveBeenCalledWith('sid-other')
    )
    await waitFor(() =>
      expect(toast.success).toHaveBeenCalledWith('Session signed out')
    )
    expect(navigateMock).not.toHaveBeenCalled()
  })

  it('signs out every other device when the staff member confirms sign out others', async () => {
    mockSessions([CURRENT_SESSION, OTHER_SESSION])
    vi.mocked(revokeOtherLoginSessions).mockResolvedValue({
      success: true,
      message: '',
    })

    renderWorkspace()

    // The button stays disabled until the session list has loaded.
    await screen.findByText('Safari · iOS')
    fireEvent.click(
      screen.getByRole('button', { name: 'Sign out other sessions' })
    )
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(
      within(dialog).getByRole('button', { name: 'Sign out others' })
    )

    await waitFor(() =>
      expect(revokeOtherLoginSessions).toHaveBeenCalledTimes(1)
    )
    await waitFor(() =>
      expect(toast.success).toHaveBeenCalledWith('Other sessions signed out')
    )
  })

  it('disables sign out other sessions when this device is the only session', async () => {
    mockSessions([CURRENT_SESSION])

    renderWorkspace()

    const button = await screen.findByRole('button', {
      name: 'Sign out other sessions',
    })
    expect(button.hasAttribute('disabled')).toBe(true)
  })

  it('clears client state and goes to sign-in when this device is signed out', async () => {
    mockSessions([CURRENT_SESSION, OTHER_SESSION])
    vi.mocked(revokeLoginSession).mockResolvedValue({
      success: true,
      message: '',
    })

    renderWorkspace()

    fireEvent.click(await screen.findByRole('button', { name: 'Sign out' }))
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Sign out' }))

    await waitFor(() =>
      expect(revokeLoginSession).toHaveBeenCalledWith('sid-current')
    )
    await waitFor(() =>
      expect(clearAuthenticatedClientState).toHaveBeenCalled()
    )
    expect(navigateMock).toHaveBeenCalledWith({
      to: '/sign-in',
      replace: true,
    })
  })

  it('shows the server error toast when revoking a session fails', async () => {
    mockSessions([CURRENT_SESSION, OTHER_SESSION])
    vi.mocked(revokeLoginSession).mockResolvedValue({
      success: false,
      message: 'Session not found',
    })

    renderWorkspace()

    fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }))
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }))

    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith('Session not found')
    )
    expect(toast.success).not.toHaveBeenCalled()
  })

  it('shows the server error toast when signing out other sessions fails', async () => {
    mockSessions([CURRENT_SESSION, OTHER_SESSION])
    vi.mocked(revokeOtherLoginSessions).mockResolvedValue({
      success: false,
      message: 'Unable to sign out other sessions',
    })

    renderWorkspace()

    // The button stays disabled until the session list has loaded.
    await screen.findByText('Safari · iOS')
    fireEvent.click(
      screen.getByRole('button', { name: 'Sign out other sessions' })
    )
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(
      within(dialog).getByRole('button', { name: 'Sign out others' })
    )

    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith(
        'Unable to sign out other sessions'
      )
    )
    expect(toast.success).not.toHaveBeenCalled()
  })

  it('shows an error state with retry when the session list fails to load', async () => {
    vi.mocked(getLoginSessions).mockResolvedValue({
      success: false,
      message: 'Failed to load login sessions',
    })

    renderWorkspace()

    expect(
      await screen.findByText('Unable to load login sessions')
    ).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeTruthy()
  })
})

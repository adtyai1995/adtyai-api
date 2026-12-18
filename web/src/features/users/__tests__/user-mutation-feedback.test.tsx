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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import type { Row } from '@tanstack/react-table'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { Users } from '..'
import { DataTableRowActions } from '../components/data-table-row-actions'
import { UsersContext } from '../components/users-context'
import { UsersMutateDrawer } from '../components/users-mutate-drawer'
import { UsersResetPasswordDialog } from '../components/users-reset-password-dialog'
import type { User } from '../types'

const { verification, translate } = vi.hoisted(() => ({
  verification: vi.fn(),
  translate: (key: string, params?: Record<string, unknown>) => {
    const labels: Record<string, string> = {
      'Failed to {{action}} user': '{{action}}用户失败',
      'Failed to disable user': '禁用用户失败',
    }
    let result = labels[key] ?? key
    for (const [name, value] of Object.entries(params ?? {})) {
      result = result.replaceAll(`{{${name}}}`, String(value))
    }
    return result
  },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: translate, i18n: { language: 'en' } }),
}))

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn(), warning: vi.fn() },
}))

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: verification,
    isActive: false,
    dialogProps: {},
  }),
  SecureVerificationDialog: () => null,
}))

const user: User = {
  id: 101,
  username: 'alice',
  display_name: 'Alice',
  quota: 500_000,
  used_quota: 0,
  request_count: 0,
  group: 'default',
  status: 1,
  role: 1,
}

function FeedbackHarness(props: { children: ReactNode }) {
  const [refreshes, setRefreshes] = useState(0)
  const [client] = useState(
    () => new QueryClient({ defaultOptions: { queries: { retry: false } } })
  )
  return (
    <QueryClientProvider client={client}>
      <UsersContext
        value={{
          open: null,
          setOpen: vi.fn(),
          currentRow: user,
          setCurrentRow: vi.fn(),
          refreshTrigger: refreshes,
          triggerRefresh: () => setRefreshes((value) => value + 1),
          requestVerification: verification,
          verificationActive: false,
        }}
      >
        <output aria-label='Refreshes'>{refreshes}</output>
        {props.children}
      </UsersContext>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.stubGlobal('scrollTo', vi.fn())
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    addListener: vi.fn(),
    removeListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }))
  verification.mockResolvedValue({ proof_token: 'user-proof' })
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url === '/api/authz/catalog' ? { resources: [], roles: [] } : user,
    },
  }))
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

it.each(['create', 'update'] as const)(
  'warns about committed %s recovery and refreshes without reporting full success',
  async (operation) => {
    const response = {
      data: {
        success: true,
        committed: true,
        recovery_required: true,
        post_commit_warnings: ['policy_reload_failed'],
        message: '',
      },
    }
    if (operation === 'create') {
      vi.spyOn(api, 'post').mockResolvedValue(response)
    } else {
      vi.spyOn(api, 'put').mockResolvedValue(response)
    }
    const onOpenChange = vi.fn()
    render(
      <FeedbackHarness>
        <UsersMutateDrawer
          open
          onOpenChange={onOpenChange}
          currentRow={operation === 'update' ? user : undefined}
        />
      </FeedbackHarness>
    )
    const displayName = await screen.findByLabelText('Display Name')
    if (operation === 'create') {
      fireEvent.change(screen.getByLabelText('Username'), {
        target: { value: 'newuser' },
      })
      fireEvent.change(screen.getByLabelText('Password'), {
        target: { value: 'Abcd1234!valid' },
      })
    } else {
      await waitFor(() =>
        expect((displayName as HTMLInputElement).value).toBe('Alice')
      )
    }
    fireEvent.change(displayName, { target: { value: 'Updated name' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))

    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
    expect(screen.getByLabelText('Refreshes').textContent).toBe('1')
    expect(toast.warning).toHaveBeenCalledWith(
      'Account changes were saved, but follow-up security updates need attention. Do not repeat the operation.',
      expect.objectContaining({
        description: expect.stringContaining(
          'Permission policy reload failed.'
        ),
      })
    )
    expect(toast.success).not.toHaveBeenCalled()
  }
)

it('warns about all returned disable recovery steps while refreshing the committed user', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      committed: true,
      recovery_required: true,
      post_commit_warnings: [
        'auth_cache_publish_failed',
        'session_revoke_failed',
        'staff_session_revoke_failed',
      ],
      message: '',
      data: { role: 1, status: 2 },
    },
  })
  render(
    <FeedbackHarness>
      <DataTableRowActions row={{ original: user } as Row<User>} />
    </FeedbackHarness>
  )
  fireEvent.click(screen.getByRole('button', { name: 'Open menu' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Disable' }))

  await waitFor(() =>
    expect(screen.getByLabelText('Refreshes').textContent).toBe('1')
  )
  expect(toast.warning).toHaveBeenCalledWith(
    'Account changes were saved, but follow-up security updates need attention. Do not repeat the operation.',
    expect.objectContaining({
      description: expect.stringContaining(
        'Authentication cache synchronization failed.'
      ),
    })
  )
  const options = vi.mocked(toast.warning).mock.calls[0][1]
  expect(options?.description).toContain('User session revocation failed.')
  expect(options?.description).toContain('Staff session revocation failed.')
  expect(toast.success).not.toHaveBeenCalled()
})

it('uses a translated disable fallback when a failed response has no server message', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({ data: { success: false } })
  render(
    <FeedbackHarness>
      <DataTableRowActions row={{ original: user } as Row<User>} />
    </FeedbackHarness>
  )
  fireEvent.click(screen.getByRole('button', { name: 'Open menu' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Disable' }))

  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('禁用用户失败'))
})

it('keeps normal successful user disable feedback and refreshes the list', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      committed: true,
      message: '',
      data: { role: 1, status: 2 },
    },
  })
  render(
    <FeedbackHarness>
      <DataTableRowActions row={{ original: user } as Row<User>} />
    </FeedbackHarness>
  )
  fireEvent.click(screen.getByRole('button', { name: 'Open menu' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Disable' }))

  await waitFor(() =>
    expect(screen.getByLabelText('Refreshes').textContent).toBe('1')
  )
  expect(toast.success).toHaveBeenCalledWith('User disabled successfully')
  expect(toast.warning).not.toHaveBeenCalled()
})

it('warns after a committed 2FA reset with nested cache and session recovery flags', async () => {
  const get = vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/user/') {
      return {
        data: {
          success: true,
          data: { items: [user], total: 1, page: 1, page_size: 20 },
        },
      }
    }
    if (url === '/api/user/sites') return { data: { success: true, data: [] } }
    if (url === '/api/authz/catalog') {
      return { data: { success: true, data: { resources: [], roles: [] } } }
    }
    return { data: { success: true, data: user } }
  })
  vi.spyOn(api, 'delete').mockResolvedValue({
    data: {
      success: true,
      message: 'Two-factor authentication reset',
      data: {
        committed: true,
        cache_sync_failed: true,
        session_revoke_failed: true,
      },
    },
  })
  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const users = createRoute({
    getParentRoute: () => authenticated,
    path: 'users/',
    component: Users,
  })
  const router = createRouter({
    routeTree: root.addChildren([authenticated.addChildren([users])]),
    history: createMemoryHistory({ initialEntries: ['/users/'] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  fireEvent.click(await screen.findByRole('button', { name: 'Open menu' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Reset 2FA' }))
  const readsBefore = get.mock.calls.filter(
    ([url]) => url === '/api/user/'
  ).length
  fireEvent.click(await screen.findByRole('button', { name: 'Reset 2FA' }))

  await waitFor(() =>
    expect(toast.warning).toHaveBeenCalledWith(
      'Account changes were saved, but follow-up security updates need attention. Do not repeat the operation.',
      expect.objectContaining({
        description: expect.stringContaining('User session revocation failed.'),
      })
    )
  )
  await waitFor(() =>
    expect(
      get.mock.calls.filter(([url]) => url === '/api/user/').length
    ).toBeGreaterThan(readsBefore)
  )
  expect(toast.success).not.toHaveBeenCalled()
})

it.each([
  ['session_revoke_failed', 'User session revocation failed.'],
  ['auth_cache_publish_failed', 'Authentication cache synchronization failed.'],
] as const)(
  'preserves the one-time generated password and warns persistently after committed %s',
  async (warning, description) => {
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        committed: true,
        recovery_required: true,
        post_commit_warnings: [warning],
        data: {
          user_id: 101,
          username: 'alice',
          generated_password: 'Generated1234Abcd',
        },
      },
    })
    render(
      <FeedbackHarness>
        <UsersResetPasswordDialog open user={user} onOpenChange={vi.fn()} />
      </FeedbackHarness>
    )
    fireEvent.click(
      screen.getByRole('button', { name: 'Reset random password' })
    )

    const password =
      await screen.findByLabelText<HTMLInputElement>('Generated password')
    expect(password.value).toBe('Generated1234Abcd')
    expect(password.readOnly).toBe(true)
    expect(screen.getByLabelText('Refreshes').textContent).toBe('1')
    expect(toast.warning).toHaveBeenCalledWith(
      'Account changes were saved, but follow-up security updates need attention. Do not repeat the operation.',
      expect.objectContaining({
        description: expect.stringContaining(description),
        duration: Infinity,
        closeButton: true,
      })
    )
    expect(toast.success).not.toHaveBeenCalled()
    expect(
      screen.queryByRole('button', { name: 'Reset random password' })
    ).toBeNull()
    expect(
      screen.queryByText(
        'All existing sessions and access tokens have been revoked.'
      )
    ).toBeNull()
    expect(
      screen.queryByText(
        /All existing sessions and personal access tokens for this user have been revoked\./
      )
    ).toBeNull()
  }
)

it('shows the one-time generated password and normal revocation confirmation after a clean reset', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        user_id: 101,
        username: 'alice',
        generated_password: 'Generated1234Abcd',
      },
    },
  })
  render(
    <FeedbackHarness>
      <UsersResetPasswordDialog open user={user} onOpenChange={vi.fn()} />
    </FeedbackHarness>
  )
  fireEvent.click(screen.getByRole('button', { name: 'Reset random password' }))

  expect(
    (await screen.findByLabelText<HTMLInputElement>('Generated password')).value
  ).toBe('Generated1234Abcd')
  expect(screen.getByLabelText('Refreshes').textContent).toBe('1')
  expect(toast.success).toHaveBeenCalledWith('Random password generated')
  expect(toast.warning).not.toHaveBeenCalled()
  expect(
    screen.getByText(
      'All existing sessions and access tokens have been revoked.'
    )
  ).toBeTruthy()
})

it('blocks non-root admins from resetting a site owner password before Step-Up', async () => {
  const siteOwner: User = {
    ...user,
    id: 202,
    username: 'owner_bob',
    adty_site_owner: true,
  }
  useAuthStore.getState().auth.setUser({
    id: 2,
    username: 'sub_admin',
    role: 10,
    permissions: {
      admin_permissions: { adty_user: { read: true, write: true } },
    },
  })
  const postSpy = vi.spyOn(api, 'post')

  const rowView = render(
    <FeedbackHarness>
      <DataTableRowActions row={{ original: siteOwner } as Row<User>} />
    </FeedbackHarness>
  )

  fireEvent.click(screen.getByRole('button', { name: 'Open menu' }))
  const resetMenuItem = await screen.findByRole('menuitem', {
    name: 'Reset random password',
  })
  expect(resetMenuItem.getAttribute('aria-disabled')).toBe('true')
  rowView.unmount()

  render(
    <FeedbackHarness>
      <UsersResetPasswordDialog open user={siteOwner} onOpenChange={vi.fn()} />
    </FeedbackHarness>
  )

  fireEvent.click(screen.getByRole('button', { name: 'Reset random password' }))
  await waitFor(() =>
    expect(toast.error).toHaveBeenCalledWith(
      "Only Root can change a site owner's password."
    )
  )
  expect(verification).not.toHaveBeenCalled()
  expect(postSpy).not.toHaveBeenCalled()
})

it('enforces the 15-character minimum for site staff passwords before requesting verification', async () => {
  const staffUser: User = {
    id: 71,
    username: 'site_staff_1',
    display_name: 'Site Staff',
    role: 1,
    status: 1,
    quota: 0,
    used_quota: 0,
    request_count: 0,
    group: 'default',
    site_id: 12,
    staff_site_id: 12,
    email: 'staff@example.com',
  }
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'root',
    role: 100,
  })
  render(
    <FeedbackHarness>
      <UsersResetPasswordDialog open user={staffUser} onOpenChange={vi.fn()} />
    </FeedbackHarness>
  )
  expect(screen.queryByRole('button', { name: '12 chars' })).toBeNull()
  expect(screen.getByRole('button', { name: '16 chars' })).toBeTruthy()
})

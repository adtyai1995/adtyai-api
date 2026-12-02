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
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { UserInfoDialog } from '../components/dialogs/user-info-dialog'

const getUserInfoMock = vi.fn()

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

vi.mock('../api', () => ({
  getUserInfo: (...args: unknown[]) => getUserInfoMock(...args),
}))

describe('UserInfoDialog', () => {
  afterEach(() => {
    cleanup()
    getUserInfoMock.mockReset()
  })

  it('shows User ID and Username while hiding retired User Group', async () => {
    useAuthStore.setState({
      auth: {
        ...useAuthStore.getState().auth,
        user: { id: 1, username: 'root', role: 100 } as never,
      },
    })
    getUserInfoMock.mockResolvedValueOnce({
      success: true,
      data: {
        id: 4242,
        username: 'alice_demo',
        display_name: 'Alice',
        quota: 500000,
        used_quota: 250000,
        request_count: 12,
        group: 'auto',
      },
    })

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={qc}>
        <UserInfoDialog userId={4242} open onOpenChange={() => {}} />
      </QueryClientProvider>
    )

    expect(await screen.findByText('alice_demo')).toBeTruthy()
    expect(screen.getByText('User ID')).toBeTruthy()
    expect(screen.getByText('4242')).toBeTruthy()
    expect(screen.queryByText('User Group')).toBeNull()
    expect(screen.queryByText('Auto')).toBeNull()
  })
})

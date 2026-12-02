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
import { afterEach, describe, expect, it, vi } from 'vitest'

import { TeamBindAndLifecycleActions } from '../team-keys-section'
import type { TeamMine } from '../team-types'

const apiPostMock = vi.fn()
const navigateMock = vi.fn()

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, string>) =>
      params
        ? Object.entries(params).reduce(
            (acc, [k, v]) => acc.replaceAll(`{{${k}}}`, String(v)),
            key
          )
        : key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigateMock,
}))

vi.mock('@/lib/api', () => ({
  api: {
    post: (...args: unknown[]) => apiPostMock(...args),
  },
  getSelf: vi.fn(),
}))

describe('TeamBindAndLifecycleActions leader close confirmation', () => {
  afterEach(() => {
    cleanup()
    apiPostMock.mockReset()
  })

  it('requires destructive confirmation dialog showing locked balance and employee disablement before closing team', async () => {
    const team: TeamMine = {
      team_id: 77,
      name: 'Alpha Team',
      role: 'leader',
      shared_quota: 2500000, // $5.00
      status: 'active',
    }
    const onRun = vi.fn(async (fn: () => Promise<void>) => {
      await fn()
    })
    const onClearError = vi.fn()

    const qc = new QueryClient()
    render(
      <QueryClientProvider client={qc}>
        <TeamBindAndLifecycleActions
          team={team}
          pending={false}
          error=''
          onClearError={onClearError}
          onRun={onRun}
        />
      </QueryClientProvider>
    )

    // First click opens destructive ConfirmDialog and does NOT call API.
    fireEvent.click(screen.getByRole('button', { name: 'Close team' }))
    expect(apiPostMock).not.toHaveBeenCalled()

    const dialog = await screen.findByRole('alertdialog')
    expect(dialog.textContent).toContain('permanent and cannot be undone')
    expect(dialog.textContent).toContain('locked in the closed team account')
    expect(dialog.textContent).toContain('permanently disabled')
    expect(dialog.textContent).toContain('$5')

    // Canceling closes the dialog without calling API.
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => {
      expect(screen.queryByRole('alertdialog')).toBeNull()
    })
    expect(apiPostMock).not.toHaveBeenCalled()

    // Re-open and confirm -> posts to /api/adty/teams/77/close.
    apiPostMock.mockResolvedValueOnce({ data: { success: true } })
    fireEvent.click(screen.getByRole('button', { name: 'Close team' }))
    await screen.findByRole('alertdialog')
    fireEvent.click(screen.getByRole('button', { name: 'Confirm close' }))

    await waitFor(() => {
      expect(apiPostMock).toHaveBeenCalledWith('/api/adty/teams/77/close')
    })
  })
})

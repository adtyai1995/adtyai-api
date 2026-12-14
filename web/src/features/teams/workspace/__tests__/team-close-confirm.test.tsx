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
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { setAuthQueryData } from '@/hooks/use-auth-query'
import { useAuthStore } from '@/stores/auth-store'

import {
  TeamBindAndLifecycleActions,
  TeamKeysSection,
} from '../team-keys-section'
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

describe('Team key and membership changes', () => {
  const qc = new QueryClient()

  afterEach(() => {
    cleanup()
    qc.clear()
    useAuthStore.getState().auth.reset()
    apiPostMock.mockReset()
    navigateMock.mockReset()
  })

  function openActions(role = 'leader') {
    useAuthStore.getState().auth.setUser({ id: 3, username: 'member', role: 1 })
    const team: TeamMine = {
      team_id: 77,
      name: 'Alpha Team',
      role,
      shared_quota: 2500000, // $5.00
      status: 'active',
      keys: [{ token_id: 8, user_id: 3, name: 'Bound', status: 'active' }],
    }
    const onRun = vi.fn((fn: () => Promise<void>) => fn())
    render(
      <QueryClientProvider client={qc}>
        <TeamBindAndLifecycleActions
          team={team}
          pending={false}
          error=''
          onClearError={vi.fn()}
          onRun={onRun}
        />
        <TeamKeysSection team={team} isActive pending={false} onRun={onRun} />
      </QueryClientProvider>
    )
    return onRun
  }

  it.each(['Bind key', 'Revoke key', 'Leave team', 'Close team'])(
    '%s removes stale key rows and prices only for the acting user',
    async (action) => {
      const onRun = openActions(action === 'Leave team' ? 'member' : 'leader')
      const key =
        action === 'Bind key' ? { id: 7, team_id: 0 } : { id: 8, team_id: 77 }
      const quote = { team_group_ratio: { vip: 0.5 } }
      const lists = [
        ['keys', 3, 1, 20, '', '', 0],
        ['keys', 3, 2, 10, 'filtered', '', 1],
      ]
      const prices = [['pricing'], ['pricing', 'vip'], ['user-groups', 3]]
      const detail = ['api-key', 3, key.id]
      for (const list of lists) setAuthQueryData(qc, list, { items: [key] })
      for (const price of prices) setAuthQueryData(qc, price, quote)
      setAuthQueryData(qc, detail, { data: key })
      qc.setQueryData(['pricing', { authUserId: 4 }], quote)
      apiPostMock.mockResolvedValueOnce({ data: { success: true } })

      if (action === 'Bind key') {
        fireEvent.change(screen.getByLabelText('Token id'), {
          target: { value: '7' },
        })
      }
      fireEvent.click(screen.getByRole('button', { name: action }))
      if (action === 'Leave team' || action === 'Close team') {
        const name = action === 'Leave team' ? 'Confirm leave' : 'Confirm close'
        fireEvent.click(await screen.findByRole('button', { name }))
      }
      await act(async () => {
        await onRun.mock.results[0].value
      })

      for (const prefix of [...lists, detail, ...prices]) {
        expect(qc.getQueryData([...prefix, { authUserId: 3 }])).toBeUndefined()
      }
      expect(qc.getQueryData(['pricing', { authUserId: 4 }])).toEqual(quote)
    }
  )

  it('keeps the existing personal key when binding fails', async () => {
    const onRun = openActions()
    const key = { id: 7, team_id: 0 }
    setAuthQueryData(qc, ['api-key', 3, 7], { data: key })
    apiPostMock.mockResolvedValueOnce({ data: { success: false } })
    fireEvent.change(screen.getByLabelText('Token id'), {
      target: { value: '7' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Bind key' }))
    await expect(onRun.mock.results[0].value).rejects.toThrow()
    expect(qc.getQueryData(['api-key', 3, 7, { authUserId: 3 }])).toEqual({
      data: key,
    })
  })

  it('requires destructive confirmation dialog showing locked balance and employee disablement before closing team', async () => {
    openActions()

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

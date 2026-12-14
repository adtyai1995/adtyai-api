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
import { afterEach, expect, it, vi } from 'vitest'

import { TeamInvitesSection } from '../team-invites-section'

const { getMock, postMock } = vi.hoisted(() => ({
  getMock: vi.fn(),
  postMock: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  api: {
    get: getMock,
    post: postMock,
  },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: { hours: number }) =>
      params ? key.replace('{{hours}}', String(params.hours)) : key,
  }),
}))

afterEach(() => {
  cleanup()
  vi.resetAllMocks()
})

it('enforces the employee invite validity range before posting whole seconds', async () => {
  getMock.mockResolvedValue({ data: { success: true, data: { items: [] } } })
  postMock.mockResolvedValue({
    data: { success: true, data: { code: 'test-invite' } },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <TeamInvitesSection
        team={{
          team_id: 77,
          name: 'Alpha Team',
          role: 'leader',
          shared_quota: 0,
          status: 'active',
        }}
        pending={false}
        onPendingChange={vi.fn()}
        onErrorChange={vi.fn()}
        onRun={async (action) => action()}
      />
    </QueryClientProvider>
  )

  const validity = screen.getByLabelText<HTMLInputElement>('Validity (hours)')
  const create = screen.getByRole('button', { name: 'Create invite' })
  for (const hours of ['169', '0.0001']) {
    fireEvent.change(validity, { target: { value: hours } })
    fireEvent.click(create)
    expect(postMock).not.toHaveBeenCalled()
    expect(validity.getAttribute('aria-invalid')).toBe('true')
    expect(screen.getByRole('alert').textContent).toBe(
      'Invite validity must be greater than 0 and no more than 168 hours'
    )
  }

  fireEvent.change(validity, { target: { value: '168' } })
  fireEvent.click(create)
  expect(postMock).toHaveBeenNthCalledWith(1, '/api/adty/teams/77/invites', {
    ttl_seconds: 604800,
  })
  const link = await screen.findByLabelText<HTMLInputElement>(
    'Employee registration link'
  )
  expect(link.value).toContain('/team-register/test-invite?kind=employee')

  fireEvent.change(validity, { target: { value: '1.5' } })
  fireEvent.click(create)
  await waitFor(() => {
    expect(postMock).toHaveBeenNthCalledWith(2, '/api/adty/teams/77/invites', {
      ttl_seconds: 5400,
    })
  })
  expect(screen.queryByRole('alert')).toBeNull()
})

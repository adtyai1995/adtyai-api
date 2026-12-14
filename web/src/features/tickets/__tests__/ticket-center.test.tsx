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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { TicketActivityLog } from '../ticket-activity-log'
import { TicketCenter } from '../ticket-center'

vi.mock('@/lib/api', () => ({
  api: {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    delete: vi.fn(),
  },
}))

vi.mock('@/hooks/use-sidebar-badges', () => ({
  invalidateSidebarBadges: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('@/components/dialog', () => ({
  Dialog: (props: {
    open?: boolean
    title?: React.ReactNode
    children?: React.ReactNode
    footer?: React.ReactNode
  }) =>
    props.open ? (
      <div role='dialog'>
        <h2>{props.title}</h2>
        {props.children}
        {props.footer}
      </div>
    ) : null,
}))

vi.mock('@/components/confirm-dialog', () => ({
  ConfirmDialog: () => null,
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
  }),
}))

function createClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
}

describe('TicketCenter redesign', () => {
  beforeEach(() => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 7, username: 'admin', role: 100 })
  })

  afterEach(() => {
    cleanup()
    useAuthStore.getState().auth.reset('complete')
    vi.clearAllMocks()
  })

  it('renders user ticket list with ticket_no, pills, pagination, and opens create modal', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          total: 1,
          can_view_team: false,
          can_manage: false,
          image_policy: {
            max_bytes: 5_000_000,
            max_count: 5,
            max_total: 20_000_000,
            max_side: 4096,
            max_pixels: 16_000_000,
          },
          tickets: [
            {
              id: 97,
              ticket_no: 'ADTY2026-000097',
              title: 'API billing question',
              type: 'billing',
              priority: 'normal',
              status: 'closed',
              user_id: 7,
              site_id: 0,
              team_id: 0,
              created_at: 1781678160,
            },
          ],
        },
      },
    })

    render(
      <QueryClientProvider client={createClient()}>
        <TicketCenter scope='personal' />
      </QueryClientProvider>
    )

    expect(await screen.findByText('API billing question')).toBeTruthy()
    expect(screen.getByText('ADTY2026-000097')).toBeTruthy()
    expect(screen.getByText('Normal')).toBeTruthy()
    expect(screen.getByText('Ticket status closed')).toBeTruthy()
    expect(screen.getByText('Page 1 of 1, 1 tickets total')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Previous page' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Next page' })).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Create ticket' }))
    expect(await screen.findByRole('dialog')).toBeTruthy()
  })

  it('labels known creation references and keeps unknown creation events visible without internal codes', () => {
    render(
      <TicketActivityLog
        detail={{
          ticket: {
            id: 1,
            type: 'billing',
            user_id: 7,
            site_id: 0,
            team_id: 0,
            title: 'Billing question',
            status: 'new',
          },
          actions: [],
          messages: [],
          can_note: false,
          can_manage: false,
          events: [
            { id: 1, action: 'create', detail: 'team_key' },
            { id: 2, action: 'create', detail: 'retired_internal_kind' },
            { id: 3, action: 'priority', detail: 'urgent' },
          ],
        }}
      />
    )
    fireEvent.click(screen.getByRole('button', { name: /Activity history/ }))
    expect(screen.getByText('New ticket · Team key ID')).toBeTruthy()
    expect(screen.getByText('New ticket')).toBeTruthy()
    expect(screen.queryByText(/retired_internal_kind|team_key/)).toBeNull()
    expect(screen.getByText('Priority · Urgent')).toBeTruthy()
  })

  it.each([
    ['Description', '🙂'.repeat(10_000)],
    ['Business reference', '🙂'.repeat(16)],
  ])(
    'protects the %s limit while preserving the draft',
    async (label, limit) => {
      vi.mocked(api.get).mockResolvedValue({
        data: { success: true, data: { total: 0, tickets: [] } },
      })
      render(
        <QueryClientProvider client={createClient()}>
          <TicketCenter scope='personal' />
        </QueryClientProvider>
      )
      fireEvent.click(
        await screen.findByRole('button', { name: 'Create ticket' })
      )
      const dialog = within(await screen.findByRole('dialog'))
      if (label === 'Business reference') {
        fireEvent.click(
          dialog.getByRole('button', { name: /Related business reference/ })
        )
        fireEvent.change(dialog.getByLabelText('Related business'), {
          target: { value: 'topup' },
        })
      }
      const field = dialog.getByLabelText(label) as HTMLInputElement
      const submit = dialog.getByRole('button', {
        name: 'Create ticket',
      }) as HTMLButtonElement
      fireEvent.change(field, { target: { value: ` ${limit} ` } })
      fireEvent.change(dialog.getByLabelText('Title'), {
        target: { value: 'Billing' },
      })
      if (label === 'Business reference') {
        fireEvent.change(dialog.getByLabelText('Description'), {
          target: { value: 'Need help' },
        })
      }
      expect(submit.disabled).toBe(false)
      const overLimit = `${limit}x`
      fireEvent.change(field, { target: { value: overLimit } })
      expect(submit.disabled).toBe(true)
      expect(field.getAttribute('aria-invalid')).toBe('true')
      expect(field.value).toBe(overLimit)
      fireEvent.click(submit)
      expect(api.post).not.toHaveBeenCalled()
      fireEvent.change(field, { target: { value: limit } })
      expect(submit.disabled).toBe(false)
      expect((dialog.getByLabelText('Title') as HTMLInputElement).value).toBe(
        'Billing'
      )
    }
  )

  it('renders admin filter bar, passes filter query params, and shows submitter username', async () => {
    const getSpy = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          total: 2,
          can_view_team: false,
          can_manage: true,
          image_policy: {
            max_bytes: 5_000_000,
            max_count: 5,
            max_total: 20_000_000,
            max_side: 4096,
            max_pixels: 16_000_000,
          },
          tickets: [
            {
              id: 117,
              ticket_no: 'ADTY2026-000117',
              title: 'Image generation balance error',
              type: 'api',
              priority: 'urgent',
              status: 'waiting_user',
              user_id: 42,
              username: 'Mysterious',
              site_id: 0,
              team_id: 0,
              created_at: 1789267140,
            },
          ],
        },
      },
    })

    render(
      <QueryClientProvider client={createClient()}>
        <TicketCenter scope='platform' />
      </QueryClientProvider>
    )

    const rowButton = (
      await screen.findByText('Image generation balance error')
    ).closest('button')
    expect(rowButton).not.toBeNull()
    if (!rowButton) return
    expect(within(rowButton).getByText('42 / Mysterious')).toBeTruthy()
    expect(within(rowButton).getByText('Urgent')).toBeTruthy()
    expect(within(rowButton).getByText('Admin replied')).toBeTruthy()

    // Verify all 7 filter inputs exist
    expect(
      screen.getByPlaceholderText('Search ticket no., title, username')
    ).toBeTruthy()
    const statusSelect = screen.getByLabelText('Status')
    const prioritySelect = screen.getByLabelText('Priority')
    const typeSelect = screen.getByLabelText('Type')
    expect(
      within(typeSelect).getByRole('option', { name: 'Platform complaint' })
    ).toBeTruthy()
    expect(screen.getByPlaceholderText('Assignee ID')).toBeTruthy()
    expect(screen.getByLabelText('Start date')).toBeTruthy()
    expect(screen.getByLabelText('End date')).toBeTruthy()

    fireEvent.change(statusSelect, { target: { value: 'waiting_user' } })
    fireEvent.change(prioritySelect, { target: { value: 'urgent' } })
    fireEvent.change(typeSelect, { target: { value: 'api' } })

    await waitFor(() => {
      const lastCall = getSpy.mock.calls.at(-1)
      expect(lastCall?.[1]?.params).toMatchObject({
        scope: 'platform',
        status: 'waiting_user',
        priority: 'urgent',
        type: 'api',
      })
    })
    fireEvent.change(typeSelect, { target: { value: 'complaint' } })
    await waitFor(() =>
      expect(getSpy.mock.calls.at(-1)?.[1]?.params).toMatchObject({
        scope: 'platform',
        type: 'complaint',
      })
    )
  })
})

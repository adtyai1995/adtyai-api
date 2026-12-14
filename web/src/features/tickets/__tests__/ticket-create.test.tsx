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
import '@testing-library/jest-dom/vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { toast, Toaster } from 'sonner'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { TicketCenter } from '../ticket-center'
import * as ticketHash from '../ticket-hash'
import { TICKET_UPLOAD_TOAST } from '../ticket-session'

const tickets = '/api/adty/tickets'
const client = new QueryClient({
  defaultOptions: { queries: { retry: false } },
})
const originalUrl = window.location.href

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset('complete')
  window.history.replaceState(null, '', originalUrl)
})

const complaintAction = 'Report this site to the platform'
const complaint = {
  id: 21,
  title: 'Order dispute',
  type: 'complaint',
  status: 'new',
}

async function renderTickets(allowComplaint = false) {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
  const account = {
    id: 7,
    username: 'member',
    role: 1,
    site_id: allowComplaint ? 5 : 0,
  }
  useAuthStore.getState().auth.setUser(account)
  const data = {
    teamId: 8,
    payer: 'personal',
    created: false,
    capacity: { remaining_count: 3, remaining_bytes: 100 },
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === `${tickets}/request-audience`) {
      return { data: { success: true, data: { audience: data.payer } } }
    }
    if (url === `${tickets}/42`) {
      const ticket = {
        id: 42,
        ticket_no: 'ADTY-0042',
        title: 'Created team ticket',
        status: 'new',
        type: 'billing',
      }
      return {
        data: {
          success: true,
          data: {
            ticket,
            messages: [],
            actions: ['reply'],
            image_capacity: data.capacity,
          },
        },
      }
    }
    if (url === `${tickets}/21`) {
      return {
        data: {
          success: true,
          data: { ticket: complaint, messages: [], actions: [] },
        },
      }
    }
    const rows = data.created ? [complaint] : []
    return {
      data: {
        success: true,
        data: {
          tickets: rows,
          total: rows.length,
          can_view_team: true,
          team_id: data.teamId,
        },
      },
    }
  })
  vi.spyOn(api, 'post').mockImplementation(async () => {
    data.created = true
    return { data: { success: true, data: complaint } }
  })
  const mount = async () => {
    const newTicket = window.location.hash === '#new-ticket'
    const { container } = render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <TicketCenter allowComplaint={allowComplaint} />
        </QueryClientProvider>
      </I18nextProvider>
    )
    Object.defineProperty(
      container.querySelector('#tickets'),
      'scrollIntoView',
      {
        value: vi.fn(),
      }
    )
    if (newTicket) await screen.findByLabelText('Ticket audience')
    else await screen.findByRole('button', { name: 'Team tickets' })
  }
  await mount()
  return Object.assign(data, { mount })
}

function navigateTo(hash: string) {
  window.history.replaceState(null, '', hash)
  fireEvent(window, new HashChangeEvent('hashchange'))
}

async function follow(hash: string) {
  navigateTo(hash)
  return within(await screen.findByRole('dialog'))
}

type Editor = ReturnType<typeof within>

function write(dialog: Editor, title: string) {
  fireEvent.change(dialog.getByLabelText('Title'), { target: { value: title } })
  fireEvent.change(dialog.getByLabelText('Description'), {
    target: { value: `Details: ${title}` },
  })
  fireEvent.change(dialog.getByLabelText('Attachments (optional)'), {
    target: {
      files: [new File(['image'], `${title}.png`, { type: 'image/png' })],
    },
  })
}

function expectEmpty(dialog: Editor) {
  expect(dialog.getByLabelText('Title')).toHaveValue('')
  expect(dialog.getByLabelText('Description')).toHaveValue('')
  expect(dialog.queryByText(/\.png$/)).toBeNull()
}

async function cancel(dialog: Editor) {
  fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
}

it('separates a cancelled voucher from another voucher and a team order, restoring its image on return', async () => {
  await renderTickets()
  const personal = await follow('#ticket:voucher:11')
  write(personal, 'Private')
  await cancel(personal)
  const team = await follow('#ticket:team_order:ORDER-7')
  expect(team.getByLabelText('Ticket audience')).toHaveValue('team')
  expectEmpty(team)
  expect(team.getByRole('button', { name: 'Create ticket' })).toBeDisabled()
  expectEmpty(await follow('#ticket:voucher:12'))
  const restored = await follow('#ticket:voucher:11')
  expect(restored.getByLabelText('Title')).toHaveValue('Private')
  expect(restored.getByLabelText('Description')).toHaveValue('Details: Private')
  expect(restored.getByText('Private.png')).toBeVisible()
})

it('starts a new draft for a different account viewing the same link', async () => {
  await renderTickets()
  const draft = await follow('#ticket:voucher:11')
  write(draft, 'Private')
  window.history.replaceState(null, '', originalUrl)
  act(() =>
    useAuthStore.getState().auth.setUser({ id: 8, username: 'other', role: 1 })
  )
  await screen.findByRole('button', { name: 'Team tickets' })
  Object.defineProperty(document.querySelector('#tickets'), 'scrollIntoView', {
    value: vi.fn(),
  })
  expectEmpty(await follow('#ticket:voucher:11'))
})

it('separates the same request when the queried payer changes and restores the personal draft', async () => {
  const data = await renderTickets()
  const dialog = await follow('#ticket:request:request-4')
  const audience = dialog.getByLabelText('Ticket audience')
  await waitFor(() => expect(audience).toHaveValue('personal'))
  write(dialog, 'Private')
  data.payer = 'team'
  await act(() =>
    client.invalidateQueries({ queryKey: ['ticket-request-audience'] })
  )
  await waitFor(() => expect(audience).toHaveValue('team'))
  expectEmpty(dialog)
  data.payer = 'personal'
  await act(() =>
    client.invalidateQueries({ queryKey: ['ticket-request-audience'] })
  )
  await waitFor(() => expect(audience).toHaveValue('personal'))
  expect(dialog.getByText('Private.png')).toBeVisible()
})

it('keeps the active draft and attachment when a previous submission finishes', async () => {
  await renderTickets()
  let release!: () => void
  const result = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.post).mockImplementationOnce(async () => {
    await result
    return { data: { success: true, data: { id: 21 } } }
  })
  const dialog = await follow('#ticket:voucher:11')
  write(dialog, 'Private')
  const other = await follow('#ticket:team_order:ORDER-7')
  fireEvent.change(other.getByLabelText('Title'), {
    target: { value: 'Shared' },
  })
  fireEvent.change(other.getByLabelText('Description'), {
    target: { value: 'Team order' },
  })
  fireEvent.click(other.getByRole('button', { name: 'Create ticket' }))
  await follow('#ticket:voucher:11')
  await act(async () => release())
  const current = within(await screen.findByRole('dialog'))
  await waitFor(() =>
    expect(current.getByRole('button', { name: 'Create ticket' })).toBeEnabled()
  )
  expect(current.getByText('Private.png')).toBeVisible()
  expect(current.getByLabelText('Description')).toHaveValue('Details: Private')
  expect(api.post).toHaveBeenCalledTimes(1)
  expect(api.post).toHaveBeenCalledWith(
    tickets,
    expect.objectContaining({
      audience: 'team',
      expected_team_id: 8,
      title: 'Shared',
      related_ref: 'ORDER-7',
    }),
    expect.anything()
  )
  expectEmpty(await follow('#ticket:team_order:ORDER-7'))
})

it('separates team drafts when the current team changes', async () => {
  const data = await renderTickets()
  const dialog = await follow('#ticket:team_order:ORDER-7')
  write(dialog, 'Team A')
  data.teamId = 9
  await act(() => client.invalidateQueries())
  await waitFor(() => expectEmpty(dialog))
  expect(dialog.queryByDisplayValue('ORDER-7')).toBeNull()
  data.teamId = 8
  await act(() => client.invalidateQueries())
  await waitFor(() => expect(dialog.getByText('Team A.png')).toBeVisible())
  expect(dialog.getByLabelText('Business reference')).toHaveValue('ORDER-7')
})

it('retains normal edits but separates manual team and business changes', async () => {
  await renderTickets()
  fireEvent.click(screen.getByRole('button', { name: 'Create ticket' }))
  const dialog = within(await screen.findByRole('dialog'))
  write(dialog, 'Private')
  fireEvent.change(dialog.getByLabelText('Issue type'), {
    target: { value: 'api' },
  })
  expect(dialog.getByText('Private.png')).toBeVisible()
  const audience = dialog.getByLabelText('Ticket audience')
  fireEvent.change(audience, { target: { value: 'team' } })
  expectEmpty(dialog)
  write(dialog, 'Shared')
  fireEvent.change(audience, { target: { value: 'personal' } })
  expect(dialog.getByText('Private.png')).toBeVisible()
  fireEvent.click(
    dialog.getByRole('button', { name: /Related business reference/ })
  )
  fireEvent.change(dialog.getByLabelText('Related business'), {
    target: { value: 'voucher' },
  })
  const ref = dialog.getByLabelText('Business reference')
  fireEvent.change(ref, { target: { value: '13' } })
  expectEmpty(dialog)
  write(dialog, 'Voucher')
  fireEvent.change(ref, { target: { value: '14' } })
  expectEmpty(dialog)
  fireEvent.change(ref, { target: { value: ' 13 ' } })
  expect(dialog.getByText('Voucher.png')).toBeVisible()
})

it('does not offer a complaint button or issue type to other accounts', async () => {
  await renderTickets()
  expect(screen.queryByRole('button', { name: complaintAction })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Create ticket' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(
    dialog.queryByRole('option', { name: 'Platform complaint' })
  ).toBeNull()
})

it('submits a separate platform-only complaint and tracks it in the personal list', async () => {
  await renderTickets(true)
  const original = await follow('#ticket:team_order:ORDER-7')
  write(original, 'Shared')
  await cancel(original)
  fireEvent.click(screen.getByRole('button', { name: 'Team tickets' }))
  fireEvent.click(screen.getByRole('button', { name: complaintAction }))
  const dialog = within(await screen.findByRole('dialog'))
  expectEmpty(dialog)
  expect(dialog.getByText(/Site staff cannot see/)).toBeVisible()
  expect(dialog.getByLabelText('Issue type')).toBeDisabled()
  expect(dialog.getByLabelText('Description')).toHaveAccessibleDescription(
    /order number/
  )
  expect(dialog.queryByLabelText('Ticket audience')).toBeNull()
  expect(
    dialog.queryByRole('button', { name: /Related business reference/ })
  ).toBeNull()
  fireEvent.change(dialog.getByLabelText('Title'), {
    target: { value: 'Order dispute' },
  })
  fireEvent.change(dialog.getByLabelText('Description'), {
    target: { value: 'Please check ORDER-7' },
  })
  fireEvent.click(dialog.getByRole('button', { name: 'Submit complaint' }))
  expect(api.post).toHaveBeenCalledWith(
    tickets,
    {
      type: 'complaint',
      title: 'Order dispute',
      priority: 'normal',
      body: 'Please check ORDER-7',
      audience: 'personal',
      related_kind: '',
      related_ref: '',
    },
    expect.anything()
  )
  expect(
    await screen.findByRole('heading', { name: 'Order dispute' })
  ).toBeVisible()
  expect(screen.getByText('Platform complaint')).toBeVisible()
  expect(screen.getByText(/Site staff cannot see/)).toBeVisible()
  expect(api.get).toHaveBeenCalledWith(`${tickets}/21`, {
    params: { scope: 'personal' },
    signal: expect.any(AbortSignal),
  })
  expect(api.post).toHaveBeenCalledTimes(1)
  fireEvent.click(screen.getByRole('button', { name: 'Back to ticket list' }))
  expect(
    await screen.findByRole('button', {
      name: /Order dispute.*Platform complaint/,
    })
  ).toBeVisible()
  const restored = await follow('#ticket:team_order:ORDER-7')
  expect(restored.getByText('Shared.png')).toBeVisible()
})

it('opens a complaint notification over an active draft without discarding its image', async () => {
  await renderTickets(true)
  const dialog = await follow('#ticket:team_order:ORDER-7')
  write(dialog, 'Team draft')
  navigateTo('#case-21')
  expect(
    await screen.findByRole('heading', { name: complaint.title })
  ).toBeVisible()
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(api.get).toHaveBeenCalledWith(`${tickets}/21`, {
    params: { scope: 'personal' },
    signal: expect.any(AbortSignal),
  })
  const restored = await follow('#ticket:team_order:ORDER-7')
  expect(restored.getByText('Team draft.png')).toBeVisible()
})

it('refreshes an already open complaint on a new notification and lets the customer confirm resolution', async () => {
  await renderTickets(true)
  navigateTo('#case-21')
  await screen.findByRole('heading', { name: complaint.title })
  vi.mocked(api.get).mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        ticket: { ...complaint, status: 'waiting_user' },
        messages: [
          {
            id: 33,
            visibility: 'public',
            author_role: 'support',
            body: 'Platform response',
            created_at: 1700000000,
          },
        ],
        actions: ['resolve'],
      },
    },
  })
  navigateTo('#case-21')
  expect(await screen.findByText('Platform response')).toBeVisible()
  fireEvent.click(
    screen.getByRole('button', { name: 'Confirm ticket resolved' })
  )
  expect(api.post).toHaveBeenCalledWith(
    `${tickets}/21/status`,
    expect.objectContaining({ status: 'resolve' }),
    expect.objectContaining({ params: { scope: 'personal' } })
  )
})

it('does not navigate away from a complaint when a previous draft finishes submitting', async () => {
  await renderTickets(true)
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.post).mockImplementationOnce(async () => {
    await pending
    return { data: { success: true, data: { id: 42 } } }
  })
  const dialog = await follow('#ticket:voucher:11')
  fireEvent.change(dialog.getByLabelText('Title'), {
    target: { value: 'New voucher' },
  })
  fireEvent.change(dialog.getByLabelText('Description'), {
    target: { value: 'Please review' },
  })
  fireEvent.click(dialog.getByRole('button', { name: 'Create ticket' }))
  navigateTo('#case-21')
  await act(async () => release())
  expect(
    await screen.findByRole('heading', { name: complaint.title })
  ).toBeVisible()
  expect(api.get).not.toHaveBeenCalledWith(`${tickets}/42`, expect.anything())
  expectEmpty(await follow('#ticket:voucher:11'))
})

it('consumes the new-ticket link once and restores the private draft without changing a linked draft', async () => {
  window.history.replaceState(
    { from: 'chat' },
    '',
    '/support?from=chat#new-ticket'
  )
  await renderTickets()
  const draft = within(screen.getByRole('dialog'))
  expect(window.history.state).toEqual({ from: 'chat' })
  expect(
    window.location.pathname + window.location.search + window.location.hash
  ).toBe('/support?from=chat')
  write(draft, 'Personal')
  fireEvent.change(draft.getByLabelText('Issue type'), {
    target: { value: 'api' },
  })
  await cancel(draft)
  fireEvent(window, new HashChangeEvent('hashchange'))
  expect(screen.queryByRole('dialog')).toBeNull()
  const linked = await follow('#ticket:team_order:ORDER-7')
  write(linked, 'Team')
  window.location.hash = '#new-ticket'
  await waitFor(() => expect(window.location.hash).toBe(''))
  const restored = within(screen.getByRole('dialog'))
  expect(restored.getByLabelText('Ticket audience')).toHaveValue('personal')
  expect(restored.getByLabelText('Issue type')).toHaveValue('api')
  expect(restored.getByLabelText('Title')).toHaveValue('Personal')
  expect(restored.getByText('Personal.png')).toBeVisible()
  expect(restored.queryByLabelText('Business reference')).toBeNull()
  expect(
    (await follow('#ticket:team_order:ORDER-7')).getByText('Team.png')
  ).toBeVisible()
  expect(api.post).not.toHaveBeenCalled()
})

function pendingSubmission() {
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.post).mockImplementationOnce(async () => {
    await pending
    return { data: { success: true, data: { id: 21, ticket_no: 'ADTY-21' } } }
  })
  return release
}

it('consumes an unchanged submitted draft even after switching A to B to A', async () => {
  await renderTickets()
  const release = pendingSubmission()
  const first = await follow('#ticket:voucher:11')
  write(first, 'Submitted')
  fireEvent.click(first.getByRole('button', { name: 'Create ticket' }))
  await follow('#ticket:voucher:12')
  await follow('#ticket:voucher:11')
  await act(async () => release())
  await screen.findByRole('heading', { name: complaint.title })
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  const restored = await follow('#ticket:voucher:11')
  expectEmpty(restored)
  expect(restored.getByRole('button', { name: 'Create ticket' })).toBeDisabled()
  expect(
    vi.mocked(api.post).mock.calls.filter(([url]) => url === tickets)
  ).toHaveLength(1)
})

it('keeps a type edit and images on a submitted reference even if another link is active when it succeeds', async () => {
  await renderTickets()
  const release = pendingSubmission()
  const first = await follow('#ticket:voucher:11')
  write(first, 'Private')
  fireEvent.click(first.getByRole('button', { name: 'Create ticket' }))
  fireEvent.change(first.getByLabelText('Issue type'), {
    target: { value: 'other' },
  })
  await follow('#ticket:voucher:12')
  await act(async () => release())
  await waitFor(() => expect(screen.queryByText('Submitting...')).toBeNull())
  const restored = await follow('#ticket:voucher:11')
  expect(restored.getByLabelText('Issue type')).toHaveValue('other')
  expect(restored.getByText('Private.png')).toBeVisible()
  expect(restored.getByLabelText('Description')).toHaveValue('Details: Private')
})

it.each(['creation', 'image processing'])(
  'stops pending image uploads on an account change during %s',
  async (phase) => {
    await renderTickets()
    const switchAccount = () =>
      act(() =>
        useAuthStore
          .getState()
          .auth.setUser({ id: 8, username: 'other', role: 1 })
      )
    const release = pendingSubmission()
    const draft = await follow('#new-ticket')
    write(draft, 'Private')
    fireEvent.click(draft.getByRole('button', { name: 'Create ticket' }))
    expect(api.post).toHaveBeenCalledOnce()
    if (phase === 'creation') {
      switchAccount()
    } else {
      vi.spyOn(ticketHash, 'hashTicketImageData').mockImplementationOnce(
        async () => {
          switchAccount()
          return 'test-image'
        }
      )
    }
    await act(async () => release())
    await waitFor(() => expect(useAuthStore.getState().auth.user?.id).toBe(8))
    await screen.findByRole('button', { name: 'Team tickets' })
    expect(api.post).toHaveBeenCalledOnce()
  }
)

it('leaves the next page URL alone when an unmounted draft completes', async () => {
  await renderTickets()
  const release = pendingSubmission()
  const first = await follow('/support#ticket:voucher:11')
  fireEvent.change(first.getByLabelText('Title'), {
    target: { value: 'Old page' },
  })
  fireEvent.change(first.getByLabelText('Description'), {
    target: { value: 'Old description' },
  })
  fireEvent.click(first.getByRole('button', { name: 'Create ticket' }))
  cleanup()
  window.history.replaceState({ page: 2 }, '', '/support#ticket:voucher:11')
  await act(async () => release())
  expect(window.location.hash).toBe('#ticket:voucher:11')
})

it('links failed initial images to the created team ticket without replacing the newer notification', async () => {
  await renderTickets()
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.post)
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { id: 42, ticket_no: 'ADTY-0042', initial_message_id: 14 },
      },
    })
    .mockImplementationOnce(async () => {
      await pending
      return { data: { success: false, message: 'File unavailable' } }
    })
  const draft = await follow('#ticket:team_order:ORDER-7')
  write(draft, 'Team')
  fireEvent.click(draft.getByRole('button', { name: 'Create ticket' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      `${tickets}/42/images`,
      expect.objectContaining({ message_id: 14 }),
      expect.objectContaining({ params: { scope: 'team', initial: '1' } })
    )
  )
  navigateTo('#case-21')
  await screen.findByRole('heading', { name: complaint.title })
  let finishNotification!: () => void
  const refreshing = new Promise<void>((resolve) => {
    finishNotification = resolve
  })
  vi.mocked(api.get).mockImplementationOnce(async () => {
    await refreshing
    return {
      data: {
        success: true,
        data: {
          ticket: { ...complaint, title: 'Latest update' },
          messages: [],
          actions: [],
        },
      },
    }
  })
  navigateTo('#case-21')
  const signal = vi.mocked(api.get).mock.calls.at(-1)?.[1]?.signal
  await act(async () => release())
  expect(signal?.aborted).toBe(false)
  await act(async () => finishNotification())
  await screen.findByRole('heading', { name: 'Latest update' })
  const open = await screen.findByRole('button', { name: 'Open ticket' })
  expect(screen.getByText(/ADTY-0042.*Ticket created/)).toBeVisible()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(window.location.hash).toBe('#case-21')
  fireEvent.click(open)
  await screen.findByRole('heading', { name: 'Created team ticket' })
  expect(window.location.hash).toBe('#case-42-team')
  expect(screen.getByRole('alert')).toHaveTextContent('ADTY-0042')
  expect(api.get).toHaveBeenLastCalledWith(
    `${tickets}/42`,
    expect.objectContaining({ params: { scope: 'team' } })
  )
})

it('restores a linked draft and its File on a same-tab route return without opening it automatically', async () => {
  const { mount } = await renderTickets(true)
  const first = await follow('#ticket:voucher:11')
  write(first, 'Private')
  cleanup()
  window.history.replaceState(null, '', '/support')
  await mount()
  expect(screen.queryByRole('dialog')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: complaintAction }))
  const report = within(await screen.findByRole('dialog'))
  expectEmpty(report)
  write(report, 'Report')
  cleanup()
  await mount()
  fireEvent.click(screen.getByRole('button', { name: complaintAction }))
  const restoredReport = within(await screen.findByRole('dialog'))
  expect(restoredReport.getByText('Report.png')).toBeVisible()
  await cancel(restoredReport)
  fireEvent.click(screen.getByRole('button', { name: 'Create ticket' }))
  const restored = within(await screen.findByRole('dialog'))
  expect(restored.getByLabelText('Business reference')).toHaveValue('11')
  expect(restored.getByLabelText('Description')).toHaveValue('Details: Private')
  expect(restored.getByText('Private.png')).toBeVisible()
  fireEvent.click(restored.getByRole('button', { name: 'Create ticket' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      `${tickets}/21/images`,
      expect.objectContaining({ data: 'aW1hZ2U=' }),
      expect.anything()
    )
  )
})

it.each(['logout', 'SID change'])(
  'forgets the draft on %s while the support route is unmounted',
  async (change) => {
    const { mount } = await renderTickets()
    const draft = await follow('#ticket:voucher:11')
    write(draft, 'Private')
    cleanup()
    const auth = useAuthStore.getState().auth
    if (change === 'logout') {
      auth.reset('complete')
      auth.setUser(auth.user)
    } else {
      auth.setBundle({
        user: { id: 7, username: 'member', role: 1 },
        session: {
          sid: 'next',
          current: true,
          login_method: 'password',
          ip: '',
          user_agent: '',
          created_at: 1,
          last_active_at: 1,
          expires_at: 2,
        },
        access_token: '',
        token_type: 'Bearer',
        access_expires_at: 2,
      })
    }
    window.history.replaceState(null, '', '/support')
    await mount()
    expectEmpty(await follow('#ticket:voucher:11'))
  }
)

it('keeps only failed initial files after leaving the page and retries on their original team message', async () => {
  const data = await renderTickets()
  let release!: () => void
  const deferred = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.post)
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { id: 42, ticket_no: 'ADTY-0042', initial_message_id: 14 },
      },
    })
    .mockResolvedValueOnce({ data: { success: true } })
    .mockImplementationOnce(async () => {
      await deferred
      return { data: { success: false, message: 'File unavailable' } }
    })
  const draft = await follow('#ticket:team_order:ORDER-7')
  write(draft, 'Shared')
  fireEvent.change(draft.getByLabelText('Attachments (optional)'), {
    target: {
      files: [new File(['retry'], 'second.png', { type: 'image/png' })],
    },
  })
  fireEvent.click(draft.getByRole('button', { name: 'Create ticket' }))
  await waitFor(() => expect(api.post).toHaveBeenCalledTimes(3))
  cleanup()
  window.history.replaceState(null, '', '/dashboard')
  render(<Toaster />)
  await act(async () => release())
  await screen.findByText(
    /Return to Support Center to retry failed image uploads/
  )
  expect(screen.queryByText(/second.png/)).toBeNull()
  cleanup()
  expect(window.location.pathname).toBe('/dashboard')
  window.history.replaceState(null, '', '/support')
  const dismiss = vi.spyOn(toast, 'dismiss')
  data.teamId = 9
  await data.mount()
  expect(screen.queryByRole('button', { name: 'Open ticket' })).toBeNull()
  expect(dismiss).toHaveBeenCalledWith(TICKET_UPLOAD_TOAST)
  data.teamId = 8
  data.capacity.remaining_bytes = 4
  await act(() => client.invalidateQueries({ queryKey: ['adty-tickets'] }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open ticket' }))
  await screen.findByRole('heading', { name: 'Created team ticket' })
  const failure = screen.getByRole('alert')
  expect(failure).toHaveTextContent('ADTY-0042')
  expect(failure).toHaveTextContent('second.png')
  expect(failure).not.toHaveTextContent('Shared.png')
  const retry = within(failure).getByRole('button', {
    name: 'Retry failed uploads',
  })
  expect(retry).toBeDisabled()
  expect(failure).toHaveTextContent('Total image size exceeds the limit')
  data.capacity = { remaining_count: 1, remaining_bytes: 5 }
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(retry).toBeEnabled())
  fireEvent.click(retry)
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect(api.post).toHaveBeenCalledTimes(4)
  expect(vi.mocked(api.post).mock.calls[3]).toEqual(
    vi.mocked(api.post).mock.calls[2]
  )
})

it('reads fresh detail after upload instead of reusing an unfinished initial GET', async () => {
  await renderTickets()
  let release!: () => void
  const uploading = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.post)
    .mockResolvedValueOnce({ data: { success: true, data: { id: 21 } } })
    .mockImplementationOnce(async () => {
      await uploading
      return { data: { success: true } }
    })
  const draft = await follow('#new-ticket')
  write(draft, 'Uploaded')
  const get = vi.mocked(api.get).getMockImplementation()
  if (!get) throw new Error('Missing ticket API fixture')
  let initial: AbortSignal | undefined
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url !== `${tickets}/21`) return get(url, config)
    if (!initial) {
      initial = config?.signal as AbortSignal
      return new Promise<never>(() => {})
    }
    return {
      data: {
        success: true,
        data: {
          ticket: { ...complaint, title: 'Updated after upload' },
          messages: [],
          actions: [],
        },
      },
    }
  })
  fireEvent.click(draft.getByRole('button', { name: 'Create ticket' }))
  await waitFor(() => expect(initial).toBeDefined())
  await act(async () => release())
  await screen.findByRole('heading', { name: 'Updated after upload' })
  expect(initial?.aborted).toBe(true)
})

it('drops a late upload failure and stops queued files after logout and re-login as the same user', async () => {
  const { mount } = await renderTickets()
  let release!: () => void
  const deferred = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.post)
    .mockResolvedValueOnce({ data: { success: true, data: { id: 21 } } })
    .mockImplementationOnce(async () => {
      await deferred
      return { data: { success: false, message: 'Upload failed' } }
    })
  const draft = await follow('#new-ticket')
  write(draft, 'First')
  write(draft, 'Second')
  fireEvent.click(draft.getByRole('button', { name: 'Create ticket' }))
  await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2))
  cleanup()
  const auth = useAuthStore.getState().auth
  auth.reset('complete')
  auth.setUser(auth.user)
  await act(async () => release())
  await mount()
  expect(screen.queryByRole('button', { name: 'Open ticket' })).toBeNull()
  expect(api.post).toHaveBeenCalledTimes(2)
})

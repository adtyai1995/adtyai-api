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
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { TicketCenter } from '../ticket-center'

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

function fillDraft(dialog: ReturnType<typeof within>) {
  fireEvent.change(dialog.getByLabelText('Title'), {
    target: { value: 'Question' },
  })
  fireEvent.change(dialog.getByLabelText('Description'), {
    target: { value: 'Need help' },
  })
}

async function openDraft(
  hash = '',
  canViewTeam = true,
  teamId: number | null = 8
) {
  const i18n = createInstance()
  await i18n.init({ lng: 'cimode' })
  useAuthStore.getState().auth.setUser({ id: 7, username: 'member', role: 1 })
  vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === `${tickets}/request-audience`) {
      const params = config?.params
      if (!params || typeof params !== 'object' || !('ref' in params)) {
        throw new Error('Missing request reference')
      }
      const ref = params.ref
      if (ref === 'missing') return { data: { success: false } }
      const audience = ref === 'req-team' ? 'team' : 'personal'
      return { data: { success: true, data: { audience } } }
    }
    if (url === `${tickets}/21`) {
      const ticket = { id: 21, title: 'Question', status: 'new', type: 'api' }
      return {
        data: { success: true, data: { ticket, actions: [], messages: [] } },
      }
    }
    const data = {
      can_view_team: canViewTeam,
      team_id: canViewTeam ? (teamId ?? undefined) : undefined,
      total: 0,
      tickets: [],
    }
    return { data: { success: true, data } }
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { id: 21 } },
  })
  const { container } = render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TicketCenter />
      </QueryClientProvider>
    </I18nextProvider>
  )
  if (canViewTeam) await screen.findByRole('button', { name: 'Team tickets' })
  if (hash) {
    Object.defineProperty(
      container.querySelector('#tickets'),
      'scrollIntoView',
      {
        value: vi.fn(),
      }
    )
    window.history.replaceState(null, '', hash)
    fireEvent(window, new HashChangeEvent('hashchange'))
  } else {
    fireEvent.click(screen.getByRole('button', { name: 'Create ticket' }))
  }
  const dialog = within(await screen.findByRole('dialog'))
  if (hash.startsWith('#ticket:request:')) {
    await waitFor(() =>
      expect(dialog.getByLabelText('Ticket audience')).not.toHaveValue('')
    )
  }
  fillDraft(dialog)
  if (!hash) {
    fireEvent.click(
      dialog.getByRole('button', { name: /Related business reference/ })
    )
  }
  return {
    dialog,
    kind: dialog.getByLabelText('Related business'),
    submit: dialog.getByRole('button', { name: 'Create ticket' }),
  }
}

it.each(['topup', 'ledger', 'voucher'])(
  'locks lookup and submission to personal when switching from a team order to %s',
  async (kind) => {
    const draft = await openDraft('#ticket:team_order:ORDER-7')
    const audience = draft.dialog.getByLabelText('Ticket audience')
    expect(audience).toHaveValue('team')
    expect(audience).toBeDisabled()
    fireEvent.change(draft.kind, { target: { value: kind } })
    expect(audience).toHaveValue('personal')
    expect(audience).toBeDisabled()
    const ref = draft.dialog.getByLabelText('Business reference')
    expect(ref).toHaveValue('')
    fireEvent.change(ref, { target: { value: ' 42 ' } })
    const link = { related_kind: kind, related_ref: '42' }
    expect(api.get).toHaveBeenCalledWith(
      tickets,
      expect.objectContaining({
        params: { scope: 'personal', ...link },
      })
    )
    expect(draft.submit).toBeDisabled()
    fillDraft(draft.dialog)
    fireEvent.click(draft.submit)
    expect(api.post).toHaveBeenCalledWith(
      tickets,
      expect.objectContaining({ audience: 'personal', ...link }),
      expect.anything()
    )
  }
)

it.each([
  ['#ticket-TOPUP-7', 'personal'],
  ['#ticket:team_key:17', 'team'],
  ['#ticket:team_balance:8', 'team'],
  ['#ticket:request:req-team', 'team'],
])(
  'locks the audience of a prefilled draft from %s to %s',
  async (hash, scope) => {
    const { dialog, submit } = await openDraft(hash)
    const audience = dialog.getByLabelText('Ticket audience')
    await waitFor(() => expect(audience).toHaveValue(scope))
    expect(audience).toBeDisabled()
    fireEvent.click(submit)
    expect(api.post).toHaveBeenCalledWith(
      tickets,
      expect.objectContaining({ audience: scope }),
      expect.anything()
    )
    const sent = vi.mocked(api.post).mock.calls[0]?.[1]
    if (scope === 'team') {
      expect(sent).toHaveProperty('expected_team_id', 8)
    } else {
      expect(sent).not.toHaveProperty('expected_team_id')
    }
  }
)

it('allows manual sharing again after removing a personal reference', async () => {
  const { dialog, kind, submit } = await openDraft('#ticket:voucher:11')
  const audience = dialog.getByLabelText('Ticket audience')
  expect(audience).toBeDisabled()
  fireEvent.change(kind, { target: { value: '' } })
  expect(audience).toBeEnabled()
  fireEvent.change(audience, { target: { value: 'team' } })
  expect(submit).toBeDisabled()
  fillDraft(dialog)
  fireEvent.click(submit)
  expect(api.post).toHaveBeenCalledWith(
    tickets,
    expect.objectContaining({
      audience: 'team',
      expected_team_id: 8,
      related_kind: '',
      related_ref: '',
    }),
    expect.anything()
  )
})

it('blocks a team link without membership and allows a personal draft after removing it', async () => {
  const { dialog, kind, submit } = await openDraft('#ticket:team_key:17', false)
  expect(await dialog.findByRole('alert')).toHaveTextContent(
    'You are not in a team'
  )
  expect(kind).toHaveValue('team_key')
  expect(submit).toBeDisabled()
  expect(api.get).not.toHaveBeenCalledWith(
    tickets,
    expect.objectContaining({
      params: expect.objectContaining({ scope: 'team' }),
    })
  )
  fireEvent.change(kind, { target: { value: '' } })
  expect(submit).toBeDisabled()
  fillDraft(dialog)
  fireEvent.click(submit)
  expect(api.post).toHaveBeenCalledWith(
    tickets,
    expect.objectContaining({ audience: 'personal' }),
    expect.anything()
  )
})

it('only uses the current request lookup and blocks submission on failure', async () => {
  const { dialog, submit } = await openDraft('#ticket:request:req-team')
  const audience = dialog.getByLabelText('Ticket audience')
  const ref = dialog.getByLabelText('Business reference')
  await waitFor(() => expect(audience).toHaveValue('team'))
  expect(audience).toBeDisabled()
  expect(submit).toBeEnabled()
  fireEvent.change(ref, { target: { value: 'missing' } })
  expect(submit).toBeDisabled()
  await dialog.findByRole('option', { name: 'Failed to load data' })
  expect(submit).toBeDisabled()
  fireEvent.change(ref, { target: { value: 'req-personal' } })
  await waitFor(() => expect(audience).toHaveValue('personal'))
  expect(submit).toBeDisabled()
  fillDraft(dialog)
  await waitFor(() => expect(submit).toBeEnabled())
  expect(audience).toHaveValue('personal')
  fireEvent.click(submit)
  expect(api.post).toHaveBeenCalledWith(
    tickets,
    expect.objectContaining({
      related_kind: 'request',
      related_ref: 'req-personal',
      audience: 'personal',
    }),
    expect.anything()
  )
})

it('clears a team order when switching to an account issue', async () => {
  const { dialog, submit } = await openDraft('#ticket:team_order:ORDER-7')
  fireEvent.change(dialog.getByLabelText('Issue type'), {
    target: { value: 'account' },
  })
  expect(dialog.getByLabelText('Ticket audience')).toHaveValue('personal')
  expect(dialog.queryByDisplayValue('ORDER-7')).not.toBeInTheDocument()
  expect(submit).toBeDisabled()
  fillDraft(dialog)
  fireEvent.click(submit)
  expect(api.post).toHaveBeenCalledWith(
    tickets,
    expect.objectContaining({
      type: 'account',
      audience: 'personal',
      related_kind: '',
      related_ref: '',
    }),
    expect.anything()
  )
})

it('keeps account issues private even when the linked request belongs to the team', async () => {
  const { dialog, kind, submit } = await openDraft()
  const audience = dialog.getByLabelText('Ticket audience')
  fireEvent.change(audience, { target: { value: 'team' } })
  fireEvent.change(dialog.getByLabelText('Issue type'), {
    target: { value: 'account' },
  })
  expect(audience).toHaveValue('personal')
  expect(audience).toBeDisabled()
  expect(dialog.queryByRole('option', { name: 'Team order' })).toBeNull()
  fireEvent.change(kind, { target: { value: 'request' } })
  const ref = dialog.getByLabelText('Business reference')
  fireEvent.change(ref, { target: { value: 'req-team' } })
  const alert = await dialog.findByRole('alert')
  expect(ref).toHaveAccessibleDescription(alert.textContent ?? '')
  expect(ref).toHaveAttribute('aria-invalid', 'true')
  expect(audience).toHaveValue('personal')
  expect(submit).toBeDisabled()
  expect(api.get).not.toHaveBeenCalledWith(
    tickets,
    expect.objectContaining({
      params: expect.objectContaining({ related_ref: 'req-team' }),
    })
  )
  fireEvent.change(ref, { target: { value: 'req-personal' } })
  await waitFor(() => expect(audience).toHaveValue('personal'))
  expect(submit).toBeDisabled()
  fillDraft(dialog)
  await waitFor(() => expect(submit).toBeEnabled())
  fireEvent.click(submit)
  expect(api.post).toHaveBeenCalledWith(
    tickets,
    expect.objectContaining({
      type: 'account',
      audience: 'personal',
      related_ref: 'req-personal',
    }),
    expect.anything()
  )
})

it.each([null, 0, -1, 1.5, Number.MAX_SAFE_INTEGER + 1])(
  'blocks team submissions when a list grants visibility but has no valid team ID (%s)',
  async (id) => {
    const { dialog, submit } = await openDraft('#ticket:team_key:17', true, id)
    expect(dialog.getByRole('alert')).toHaveTextContent('Team ID unavailable')
    expect(submit).toBeDisabled()
    fireEvent.click(submit)
    expect(api.post).not.toHaveBeenCalled()
    expect(api.get).not.toHaveBeenCalledWith(
      tickets,
      expect.objectContaining({
        params: expect.objectContaining({ scope: 'team' }),
      })
    )
  }
)

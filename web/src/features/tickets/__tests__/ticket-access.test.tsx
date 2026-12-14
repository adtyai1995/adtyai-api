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
  vi.unstubAllGlobals()
  useAuthStore.getState().auth.reset('complete')
  window.history.replaceState(null, '', originalUrl)
})

const denied = {
  data: { success: false, message_key: 'No permission to perform this action' },
}

function notify(hash: string) {
  window.history.replaceState(null, '', hash)
  fireEvent(window, new HashChangeEvent('hashchange'))
}

function detail(id: number, title: string) {
  return {
    data: {
      success: true,
      data: {
        ticket: { id, title, type: 'api', status: 'new' },
        messages: [
          {
            id: 8,
            visibility: 'public',
            body: `Body ${id}`,
            author_id: 9,
            created_at: 1700000000,
          },
        ],
        images: [{ id: 33, visibility: 'public', can_delete: true }],
        actions: ['reply', 'note'],
        can_note: true,
      },
    },
  }
}

async function openWorkspace(scope: 'personal' | 'staff' = 'personal') {
  const i18n = createInstance()
  await i18n.init({ lng: 'cimode' })
  useAuthStore.getState().auth.setUser({ id: 7, username: 'member', role: 1 })
  const state = {
    allowTeam: true,
    teamId: 8,
    shared: false,
    deleted: false,
    denyDetail: false,
  }
  vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url.includes('/images/')) {
      if (!state.shared) return new Promise<never>(() => {})
      if (config?.responseType === 'blob') {
        return { data: new Blob(['image'], { type: 'image/png' }) }
      }
      return { data: { success: true, data: { grant: 'image-grant' } } }
    }
    if (url === `${tickets}/1`) {
      if (state.denyDetail) return denied
      const result = detail(1, 'First ticket')
      if (state.shared) {
        Object.assign(result.data.data.ticket, {
          status: 'closed',
          team_shared: true,
          team_id: 8,
        })
      }
      if (state.deleted) result.data.data.images = []
      return result
    }
    if (url === `${tickets}/2`) return detail(2, 'Second ticket')
    const params = config?.params
    const team =
      params &&
      typeof params === 'object' &&
      'scope' in params &&
      params.scope === 'team'
    if (team && !state.allowTeam) return denied
    const row = {
      id: 1,
      title: team ? 'Team item' : 'Personal item',
      type: 'api',
      status: 'new',
    }
    return {
      data: {
        success: true,
        data: {
          tickets: [row],
          total: 1,
          can_view_team: state.allowTeam,
          team_id: state.allowTeam ? state.teamId : undefined,
        },
      },
    }
  })
  const { container } = render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TicketCenter scope={scope} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  Object.defineProperty(container.querySelector('#tickets'), 'scrollIntoView', {
    value: vi.fn(),
  })
  await screen.findByText('Personal item')
  return state
}

it('discards the first unfinished read when another notification targets the same ticket', async () => {
  await openWorkspace()
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.get).mockImplementationOnce(async () => {
    await pending
    return detail(1, 'Stale response')
  })
  notify('#case-1')
  const signal = vi.mocked(api.get).mock.calls.at(-1)?.[1]?.signal
  notify('#case-1')
  expect(signal?.aborted).toBe(true)
  await screen.findByRole('heading', { name: 'First ticket' })
  await act(async () => release())
  expect(screen.queryByText('Stale response')).toBeNull()
})

it.each(['permission', 'not found', 'HTTP 403'])(
  'keeps a draft offline but removes content and reply actions after %s, including on an offline retry',
  async (failure) => {
    await openWorkspace()
    notify('#case-1-team')
    await screen.findByText('Body 1')
    fireEvent.change(screen.getByLabelText('Reply'), {
      target: { value: 'Not sent' },
    })
    vi.mocked(api.get).mockRejectedValueOnce(new Error('offline'))
    notify('#case-1-team')
    await screen.findByRole('button', { name: 'Retry' })
    expect(screen.getByLabelText('Reply')).toHaveValue('Not sent')
    expect(screen.getByText('Image #33')).toBeVisible()
    if (failure === 'HTTP 403') {
      vi.mocked(api.get).mockRejectedValueOnce({ response: { status: 403 } })
    } else if (failure === 'not found') {
      vi.mocked(api.get).mockResolvedValueOnce({
        data: { success: false, message: 'record not found' },
      })
    } else {
      vi.mocked(api.get).mockResolvedValueOnce(denied)
    }
    notify('#case-1-team')
    await waitFor(() => expect(screen.queryByText('Body 1')).toBeNull())
    expect(screen.queryByText('Image #33')).toBeNull()
    expect(screen.queryByLabelText('Reply')).toBeNull()
    expect(screen.queryByLabelText('Internal note')).toBeNull()
    vi.mocked(api.get).mockRejectedValueOnce(new Error('still offline'))
    notify('#case-1-team')
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Refresh' })).toBeEnabled()
    )
    expect(screen.queryByText('Body 1')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'My tickets' }))
    await screen.findByText('Personal item')
  }
)

it('stops showing ticket content after a refused reply and restores the unsent draft only when access returns', async () => {
  await openWorkspace()
  notify('#case-1')
  await screen.findByText('Body 1')
  fireEvent.change(screen.getByLabelText('Reply'), {
    target: { value: 'Not sent' },
  })
  vi.spyOn(api, 'post').mockResolvedValueOnce({
    data: { success: false, message: 'No permission to perform this action' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Reply' }))
  await screen.findByText('No permission to perform this action')
  expect(screen.queryByText('Body 1')).toBeNull()
  expect(screen.queryByLabelText('Reply')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByLabelText('Reply')).toHaveValue('Not sent')
  expect(screen.queryByRole('alert')).toBeNull()
})

it('hides the personal list during a team load and offers a way back when membership expires', async () => {
  const state = await openWorkspace()
  state.allowTeam = false
  fireEvent.click(screen.getByRole('button', { name: 'Team tickets' }))
  expect(screen.queryByText('Personal item')).toBeNull()
  await screen.findByRole('button', { name: 'Retry' })
  fireEvent.click(screen.getByRole('button', { name: 'My tickets' }))
  await screen.findByText('Personal item')
})

it('hides an open team ticket when its list denies access even if detail is still cached', async () => {
  const state = await openWorkspace()
  notify('#case-1-team')
  await screen.findByText('Body 1')
  state.allowTeam = false
  await act(() => client.invalidateQueries({ queryKey: ['adty-tickets'] }))
  await waitFor(() => expect(screen.queryByText('Body 1')).toBeNull())
  fireEvent.click(screen.getByRole('button', { name: 'My tickets' }))
  await screen.findByText('Personal item')
  expect(window.location.hash).not.toBe('#case-1-team')
})

it.each(['Reply', 'Internal note', 'Image', 'Delete image'])(
  'keeps a late %s failure with its own ticket',
  async (action) => {
    await openWorkspace('staff')
    notify('#case-1')
    await screen.findByText('Body 1')
    let release!: () => void
    const pending = new Promise<void>((resolve) => {
      release = resolve
    })
    const submit = vi
      .spyOn(api, action === 'Delete image' ? 'delete' : 'post')
      .mockImplementation(async () => {
        await pending
        return { data: { success: false, message: 'First ticket failed' } }
      })
    if (action === 'Image') {
      fireEvent.change(screen.getByLabelText(action), {
        target: {
          files: [new File(['test'], 'file.png', { type: 'image/png' })],
        },
      })
    } else if (action === 'Delete image') {
      fireEvent.click(screen.getByRole('button', { name: action }))
      const confirm = within(await screen.findByRole('alertdialog'))
      fireEvent.click(confirm.getByRole('button', { name: action }))
    } else {
      fireEvent.change(screen.getByLabelText(action), {
        target: { value: 'Original draft' },
      })
      fireEvent.click(screen.getByRole('button', { name: action }))
    }
    await waitFor(() => expect(submit).toHaveBeenCalled())
    notify('#case-2')
    await screen.findByText('Body 2')
    await act(async () => release())
    expect(screen.queryByText('First ticket failed')).toBeNull()
    notify('#case-1')
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'First ticket failed'
    )
  }
)

it.each(['leave', 'switch'])(
  'evicts a closed shared ticket opened from My tickets on a list-only team %s',
  async (change) => {
    const revoke = vi.fn()
    vi.stubGlobal(
      'URL',
      class extends URL {
        static createObjectURL = () => 'blob:shared-image'
        static revokeObjectURL = revoke
      }
    )
    const state = await openWorkspace()
    state.shared = true
    fireEvent.click(screen.getByText('Personal item'))
    await screen.findByText('Body 1')
    expect(await screen.findByAltText('Image #33')).toBeVisible()
    if (change === 'leave') state.allowTeam = false
    else state.teamId = 9
    await act(() =>
      client.invalidateQueries({
        queryKey: ['adty-tickets', 7, 'personal', 'list'],
      })
    )
    await screen.findByText('No permission to perform this action')
    expect(screen.queryByText('Body 1')).toBeNull()
    expect(screen.queryByText('Image #33')).toBeNull()
    expect(screen.queryByText('First ticket')).toBeNull()
    expect(screen.queryByAltText('Image #33')).toBeNull()
    expect(revoke).toHaveBeenCalledWith('blob:shared-image')
    state.allowTeam = true
    state.teamId = 8
    state.denyDetail = true
    await act(() =>
      client.invalidateQueries({
        queryKey: ['adty-tickets', 7, 'personal', 'list'],
      })
    )
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Refresh' })).toBeEnabled()
    )
    expect(screen.queryByText('Body 1')).toBeNull()
  }
)

it.each(['denied', 'transient'])(
  'rechecks a %s list on notification and only opens the ticket once access returns',
  async (failure) => {
    await openWorkspace()
    if (failure === 'denied') vi.mocked(api.get).mockResolvedValueOnce(denied)
    else vi.mocked(api.get).mockRejectedValueOnce({ response: { status: 503 } })
    await act(() =>
      client.invalidateQueries({
        queryKey: ['adty-tickets', 7, 'personal', 'list'],
      })
    )
    await screen.findByRole('button', { name: 'Retry' })
    vi.mocked(api.get).mockResolvedValueOnce(denied)
    notify('#case-1')
    await screen.findByText('No permission to perform this action')
    expect(api.get).not.toHaveBeenCalledWith(`${tickets}/1`, expect.anything())
    notify('#case-1')
    await screen.findByText('Body 1')
    expect(
      screen.queryByText('No permission to perform this action')
    ).toBeNull()
  }
)

it.each([true, false])(
  'rechecks detail after deleting an already removed image (access revoked: %s)',
  async (revoked) => {
    const state = await openWorkspace()
    notify('#case-1')
    await screen.findByText('Image #33')
    state.deleted = true
    state.denyDetail = revoked
    vi.spyOn(api, 'delete').mockResolvedValueOnce({
      data: { success: false, message: 'record not found' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Delete image' }))
    const confirm = within(await screen.findByRole('alertdialog'))
    fireEvent.click(confirm.getByRole('button', { name: 'Delete image' }))
    await waitFor(() => expect(screen.queryByText('Image #33')).toBeNull())
    if (revoked) {
      expect(screen.queryByText('Body 1')).toBeNull()
      expect(
        screen.getByText('No permission to perform this action')
      ).toBeVisible()
    } else {
      expect(screen.getByText('Body 1')).toBeVisible()
      expect(screen.getByLabelText('Reply')).toBeEnabled()
    }
  }
)

it('does not refetch an already selected ticket before its failed list is reauthorized', async () => {
  await openWorkspace()
  notify('#case-1')
  await screen.findByText('Body 1')
  vi.mocked(api.get).mockRejectedValueOnce({ response: { status: 503 } })
  await act(() =>
    client.invalidateQueries({
      queryKey: ['adty-tickets', 7, 'personal', 'list'],
    })
  )
  vi.mocked(api.get).mockClear().mockResolvedValueOnce(denied)
  notify('#case-1')
  await screen.findByText('No permission to perform this action')
  expect(api.get).not.toHaveBeenCalledWith(`${tickets}/1`, expect.anything())
  expect(screen.queryByText('Body 1')).toBeNull()
})

it('keeps unsent replies on route return but clears them on logout', async () => {
  await openWorkspace()
  notify('#case-1')
  fireEvent.change(await screen.findByLabelText('Reply'), {
    target: { value: 'My draft' },
  })
  cleanup()
  window.history.replaceState(null, '', originalUrl)
  await openWorkspace()
  notify('#case-1')
  expect(await screen.findByLabelText('Reply')).toHaveValue('My draft')
  cleanup()
  useAuthStore.getState().auth.reset('complete')
  window.history.replaceState(null, '', originalUrl)
  await openWorkspace()
  notify('#case-1')
  expect(await screen.findByLabelText('Reply')).toHaveValue('')
})

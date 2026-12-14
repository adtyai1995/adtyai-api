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

type Capacity = { remaining_count: number; remaining_bytes: number }

async function openTicket(capacity?: Capacity) {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
  useAuthStore.getState().auth.setUser({ id: 7, username: 'member', role: 1 })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url.includes('/images/')) return new Promise<never>(() => {})
    const ticket = { id: 4, title: 'Billing', status: 'new', type: 'billing' }
    const data =
      url === tickets
        ? {
            tickets: [ticket],
            total: 1,
            image_policy: { max_bytes: 8, max_total: 16, max_count: 5 },
          }
        : {
            ticket,
            messages: [],
            actions: ['reply'],
            image_capacity: capacity,
            images: [{ id: 2, size: 3, visibility: 'public' }],
          }
    return { data: { success: true, data } }
  })
  vi.spyOn(api, 'post').mockResolvedValue({ data: { success: true } })
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TicketCenter />
      </QueryClientProvider>
    </I18nextProvider>
  )
  fireEvent.click(await screen.findByText('Billing', { selector: 'p' }))
  return screen.findByLabelText('Image')
}

function pick(input: HTMLElement, ...sizes: number[]) {
  fireEvent.change(input, {
    target: {
      files: sizes.map(
        (size, i) =>
          new File([new Uint8Array(size)], `${i}.png`, { type: 'image/png' })
      ),
    },
  })
}

it('uses remaining capacity including hidden images and accepts the exact batch boundary', async () => {
  const input = await openTicket({ remaining_count: 2, remaining_bytes: 10 })
  expect(input).toHaveAccessibleDescription(
    /Images remaining: 2 .*Space left: 10 B .*Max per image: 8 B/
  )
  pick(input, 1, 1, 1)
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Image count exceeds the limit (2)'
  )
  pick(input, 6, 5)
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Total image size exceeds the limit'
  )
  pick(input, 9)
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Image exceeds the size limit'
  )
  expect(api.post).not.toHaveBeenCalled()
  pick(input, 8, 2)
  await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2))
})

it.each([
  [0, 10],
  [2, 0],
])(
  'disables adding images with %i slots and %i bytes remaining',
  async (count, bytes) => {
    const input = await openTicket({
      remaining_count: count,
      remaining_bytes: bytes,
    })
    expect(input).toBeDisabled()
    expect(screen.getByLabelText('Reply')).toBeEnabled()
  }
)

it('uses visible sizes and the ticket policy for legacy detail responses', async () => {
  const input = await openTicket()
  expect(screen.getByText(/Images used 1\/5/)).toBeVisible()
  pick(input, 8, 6)
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Total image size exceeds the limit'
  )
  expect(api.post).not.toHaveBeenCalled()
})

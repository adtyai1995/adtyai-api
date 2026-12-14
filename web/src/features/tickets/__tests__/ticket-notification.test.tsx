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
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import axios, { AxiosError } from 'axios'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

const originalAdapter = axios.defaults.adapter
const originalUrl = window.location.href
const client = new QueryClient({
  defaultOptions: { queries: { retry: false } },
})

afterEach(() => {
  cleanup()
  client.clear()
  axios.defaults.adapter = originalAdapter
  useAuthStore.getState().auth.reset('complete')
  window.history.replaceState(null, '', originalUrl)
})

it('rechecks the list and reads the notification after a list 401 and a refresh 503', async () => {
  const requests: string[] = []
  const list = '/api/adty/tickets'
  const refresh = '/api/user/auth/refresh'
  const detail = `${list}/21`
  let recovered = false
  // Install the transport before both Axios instances are created so the
  // real interceptor, refresh outcome and ticket error handling run together.
  axios.defaults.adapter = async (config) => {
    const path = config.url ?? ''
    requests.push(path)
    const response = { config, headers: {}, statusText: '' }
    if (!recovered) {
      const status = path === list ? 401 : 503
      throw new AxiosError('Unavailable', undefined, config, undefined, {
        ...response,
        status,
        data: { success: false },
      })
    }
    const data =
      path === list
        ? { tickets: [], total: 0 }
        : {
            ticket: {
              id: 21,
              title: 'Order dispute',
              type: 'complaint',
              status: 'new',
            },
            messages: [],
            actions: [],
          }
    return { ...response, status: 200, data: { success: true, data } }
  }
  const { TicketCenter } = await import('../ticket-center')
  const i18n = createInstance()
  await i18n.init({ lng: 'cimode' })
  useAuthStore.getState().auth.setUser({ id: 7, username: 'member', role: 1 })
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TicketCenter />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByRole('button', { name: 'Retry' })
  expect(requests).toEqual([list, refresh])
  recovered = true
  window.history.replaceState(null, '', '/support#case-21')
  fireEvent(window, new HashChangeEvent('hashchange'))
  await screen.findByRole('heading', { name: 'Order dispute' })
  expect(requests).toEqual([list, refresh, list, detail])
  expect(screen.queryByText('No permission to perform this action')).toBeNull()
})

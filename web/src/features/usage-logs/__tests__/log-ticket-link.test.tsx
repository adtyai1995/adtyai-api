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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { LogOverviewSection } from '../components/dialogs/details/overview-section'
import { LOG_TYPE_ENUM } from '../constants'
import type { UsageLog } from '../data/schema'
import { parseLogOther } from '../lib/format'

const client = new QueryClient()
const originalAuth = useAuthStore.getState().auth
const requestId = 'usage-42'
const link = { name: 'Submit ticket' }

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  useAuthStore.setState({ auth: originalAuth })
})

async function openLog(type: number, userId = 42, other = '') {
  const log: UsageLog = {
    id: 1,
    user_id: userId,
    username: 'member',
    created_at: 1700000100,
    type,
    content: '',
    token_name: '',
    model_name: '',
    quota: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 0,
    channel_name: '',
    token_id: 0,
    group: '',
    ip: '',
    other,
    request_id: requestId,
    upstream_request_id: '',
  }
  const i18n = createInstance()
  await i18n.init({ lng: 'cimode' })
  useAuthStore.getState().auth.setUser({ id: 42, username: 'member', role: 1 })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  const router = createRouter({
    history: createMemoryHistory({ initialEntries: ['/'] }),
    routeTree: createRootRoute({
      component: () => (
        <LogOverviewSection
          log={log}
          other={parseLogOther(log.other)}
          userId={42}
          isAdmin={false}
          showAdminIp={false}
          showTiming={false}
        />
      ),
    }),
  })
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByText(requestId)
}

it.each([
  ['top-up', LOG_TYPE_ENUM.TOPUP, 42],
  ['system event', LOG_TYPE_ENUM.SYSTEM, 42],
  ['a different user', LOG_TYPE_ENUM.CONSUME, 17],
] as const)(
  'shows the trace ID but no request ticket for %s',
  async (_, type, userId) => {
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValue({ data: { success: false } })
    await openLog(type, userId)
    expect(screen.queryByRole('link', link)).not.toBeInTheDocument()
    expect(get).not.toHaveBeenCalled()
  }
)

it.each([
  [LOG_TYPE_ENUM.CONSUME, 'personal'],
  [LOG_TYPE_ENUM.ERROR, 'team'],
  [LOG_TYPE_ENUM.REFUND, 'personal'],
] as const)(
  'links a verified type %i log to the original request',
  async (type, audience) => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { audience } },
    })
    await openLog(type)
    expect(await screen.findByRole('link', link)).toHaveAttribute(
      'href',
      `/support#ticket:request:${requestId}`
    )
    expect(get).toHaveBeenCalledWith(
      '/api/adty/tickets/request-audience',
      expect.objectContaining({ params: { ref: requestId } })
    )
  }
)

it('keeps the ticket link hidden while checking and after an unproven refund', async () => {
  let finish!: () => void
  const pending = new Promise<void>((resolve) => {
    finish = resolve
  })
  const get = vi.spyOn(api, 'get').mockImplementation(async () => {
    await pending
    return { data: { success: false } }
  })
  await openLog(LOG_TYPE_ENUM.REFUND)
  await waitFor(() => expect(get).toHaveBeenCalled())
  expect(screen.queryByRole('link', link)).not.toBeInTheDocument()
  finish()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(screen.queryByRole('link', link)).not.toBeInTheDocument()
})

it.each([
  [0, '/wallet', 'topup'],
  [9, '/my-team', 'team_order'],
] as const)(
  'links team ID %i to the order in %s and a %s ticket',
  async (teamId, path, kind) => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { team: { team_id: 9, status: 'active' } } },
    })
    const other = JSON.stringify({
      topup_order: { trade_no: 'PAY-87', team_id: teamId },
    })
    await openLog(LOG_TYPE_ENUM.TOPUP, 42, other)
    expect(await screen.findByRole('link', { name: 'PAY-87' })).toHaveAttribute(
      'href',
      `${path}?trade_no=PAY-87`
    )
    expect(screen.getByRole('link', link)).toHaveAttribute(
      'href',
      `/support#ticket:${kind}:PAY-87`
    )
    expect(get).not.toHaveBeenCalledWith(
      '/api/adty/tickets/request-audience',
      expect.anything()
    )
  }
)

it('does not link a previous team order to the current team', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { team: { team_id: 20, status: 'active' } } },
  })
  await openLog(
    LOG_TYPE_ENUM.TOPUP,
    42,
    JSON.stringify({
      topup_order: { trade_no: 'OLD-TEAM', team_id: 9 },
    })
  )
  await waitFor(() => expect(get).toHaveBeenCalled())
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(screen.queryByRole('link')).not.toBeInTheDocument()
})

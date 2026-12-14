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
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { formatQuota } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { getFlowQuotaDates } from '../api'
import { FlowCharts } from '../components/flow/flow-charts'

vi.mock('../api', () => ({ getFlowQuotaDates: vi.fn() }))
vi.mock('@/lib/vchart-core', () => ({ VChartCore: () => null }))
vi.mock('@/lib/use-chart-theme', () => ({
  useChartTheme: () => ({ resolvedTheme: 'light', themeReady: true }),
}))
vi.mock('@/lib/theme-color', async (original) => ({
  ...(await original<typeof import('@/lib/theme-color')>()),
  useThemeColor: () => '#222222',
}))
vi.mock('@/lib/chart-theme', async (original) => {
  const palette = ['#223344', '#556677']
  return {
    ...(await original<typeof import('@/lib/chart-theme')>()),
    useChartPalette: () => palette,
  }
})
vi.mock('react-i18next', () => {
  const t = (key: string) => key
  return { useTranslation: () => ({ t, i18n: { language: 'en' } }) }
})

const row = {
  user_id: 77,
  username: 'alice-private',
  node_name: 'private-node',
  use_group: 'private-group',
  token_id: 23,
  token_name: 'private-token',
  channel_id: 42,
  channel_name: 'private-channel',
  model_name: 'public-model',
  quota: 5_000_000,
  count: 7,
  token_used: 42,
}
let client: QueryClient

function panel(sensitiveVisible: boolean) {
  return (
    <QueryClientProvider client={client}>
      <FlowCharts sensitiveVisible={sensitiveVisible} />
    </QueryClientProvider>
  )
}

async function openUsers(user: ReturnType<typeof userEvent.setup>) {
  const input = screen.getByRole('combobox', { name: 'All users' })
  await user.click(input)
  if (input.getAttribute('aria-expanded') !== 'true') {
    await user.keyboard('{ArrowDown}')
  }
}

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'administrator',
    role: ROLE.SUPER_ADMIN,
  })
  vi.mocked(getFlowQuotaDates).mockResolvedValue({ success: true, data: [row] })
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
  )
  Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', {
    configurable: true,
    value: vi.fn(),
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
  vi.mocked(getFlowQuotaDates).mockReset()
  vi.unstubAllGlobals()
})

describe('flow filters', () => {
  it('formats each user option in the selected metric', async () => {
    const user = userEvent.setup()
    render(panel(true))
    await openUsers(user)
    const option = await screen.findByRole('option', { name: /alice-private/ })
    expect(option.textContent).toContain(formatQuota(row.quota))
    await user.keyboard('{Escape}')
    await user.click(screen.getByRole('tab', { name: 'By requests' }))
    await openUsers(user)
    expect(
      (await screen.findByRole('option', { name: /alice-private/ })).textContent
    ).toMatch(/·\s*7$/)
  })

  it('masks user and node choices and preserves a removable selected node after a refresh', async () => {
    const user = userEvent.setup()
    const view = render(panel(true))
    const trigger = screen.getByRole('button', { name: 'Filter by node' })
    await user.click(trigger)
    await user.click(await screen.findByText(row.node_name))
    await user.keyboard('{Escape}')
    expect(
      screen.getByRole('button', { name: 'Remove node filter' })
    ).toBeTruthy()

    view.rerender(panel(false))
    await user.click(trigger)
    expect(await screen.findByText(row.model_name)).toBeTruthy()
    for (const label of [
      row.node_name,
      row.use_group,
      row.channel_name,
      row.token_name,
    ]) {
      expect(document.body.textContent).not.toContain(label)
    }
    await user.keyboard('{Escape}')
    await openUsers(user)
    expect(await screen.findByRole('option')).toBeTruthy()
    expect(document.body.textContent).not.toContain(row.username)
    await user.keyboard('{Escape}')

    vi.mocked(getFlowQuotaDates).mockResolvedValue({ success: true, data: [] })
    await act(async () => {
      await client.invalidateQueries()
    })
    await waitFor(() =>
      expect(screen.getByText('No flow data available')).toBeTruthy()
    )
    expect(document.body.textContent).not.toContain(row.node_name)
    await user.click(screen.getByRole('button', { name: 'Remove node filter' }))
    expect(
      screen.queryByRole('button', { name: 'Remove node filter' })
    ).toBeNull()
  })
})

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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ApiInfoPanel } from '../components/overview/api-info-panel'

const { status } = vi.hoisted(() => ({ status: { api_base_url: '' } }))
vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status, loading: false }),
}))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

function renderPanel() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <ApiInfoPanel />
    </QueryClientProvider>
  )
  return client
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  status.api_base_url = ''
})

describe('dashboard API address', () => {
  it('retries a failed site query and displays the recovered address', async () => {
    const url = 'https://api.example.test'
    const get = vi
      .spyOn(api, 'get')
      .mockRejectedValueOnce(new Error('Site unavailable'))
      .mockResolvedValueOnce({
        data: { success: true, data: { api_base_url: url } },
      })
    renderPanel()

    const retry = await screen.findByRole('button', { name: 'Retry' })
    expect(screen.queryByText('API address is not configured yet')).toBeNull()
    await userEvent.click(retry)
    expect(await screen.findByText(url)).toBeTruthy()
    expect(get).toHaveBeenCalledTimes(2)
  })

  it('displays the status address when the site query fails', async () => {
    status.api_base_url = 'https://fallback.example.test'
    vi.spyOn(api, 'get').mockRejectedValue(new Error('Site unavailable'))
    const client = renderPanel()
    await waitFor(() =>
      expect(client.getQueryState(['adty', 'site'])?.status).toBe('error')
    )
    expect(screen.getByText(status.api_base_url)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('shows the unconfigured state after a successful response with no address', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { api_base_url: '' } },
    })
    renderPanel()
    expect(
      await screen.findByText('API address is not configured yet')
    ).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })
})

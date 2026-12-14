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
import { QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { toast } from 'sonner'
import { afterEach, expect, it, onTestFinished, vi } from 'vitest'

import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'

import { SiteOwnerCenter } from '..'
import { siteOwnerKeys } from '../api'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}))

vi.mock('@tanstack/react-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  useNavigate: () => vi.fn(),
}))

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

it('acknowledges a committed brand on partial readback and recovers the latest site without repeating the PUT', async () => {
  const client = createAppQueryClient()
  client.setDefaultOptions({ queries: { retry: false } })
  onTestFinished(() => client.clear())
  const brand = {
    name: 'Shop',
    chat_provider: 'tawk',
    tawk_property_id: 'p',
    tawk_widget_id: 'w',
  }
  const site = {
    id: 7,
    status: 'active',
    pricing_version: 4,
    domains: [],
    seo_index: true,
    brand,
  }
  const saved = { ...brand, chat_provider: 'off' }
  const fresh = {
    ...site,
    pricing_version: 5,
    brand: { ...saved, name: 'New shop' },
  }
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: true, data: site } })
    .mockRejectedValueOnce(new Error('Cannot read site details'))
    .mockResolvedValueOnce({ data: { success: true, data: fresh } })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({
      data: {
        success: true,
        data: {
          id: 7,
          status: 'active',
          seo_index: true,
          brand: saved,
          refresh_required: true,
        },
      },
    })
  const warn = vi.spyOn(toast, 'warning')
  const error = vi.spyOn(toast, 'error')
  render(
    <QueryClientProvider client={client}>
      <SiteOwnerCenter section='settings' />
    </QueryClientProvider>
  )
  fireEvent.click(await screen.findByRole('radio', { name: 'Off' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save brand' }))
  const retry = await screen.findByRole('button', { name: 'Retry' })
  expect(warn).toHaveBeenCalledWith(
    'Settings saved, but site details could not be refreshed.'
  )
  expect(error).not.toHaveBeenCalled()
  expect(screen.getByText('Cannot read site details')).toBeTruthy()
  const query = client
    .getQueryCache()
    .find({ queryKey: siteOwnerKeys.site, exact: false })
  expect(query?.state.data).toEqual({ ...site, brand: saved })
  await waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>('button', { name: 'Save brand' })
        .disabled
    ).toBe(true)
  )
  fireEvent.click(retry)
  await screen.findByDisplayValue('New shop')
  expect(query?.state.data).toEqual(fresh)
  expect(put).toHaveBeenCalledOnce()
  expect(get).toHaveBeenLastCalledWith(
    '/api/adty/site/self',
    expect.objectContaining({
      disableDuplicate: true,
      signal: expect.any(AbortSignal),
    })
  )
})

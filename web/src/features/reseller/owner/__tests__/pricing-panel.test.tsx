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
import i18next from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { useAuthQuery } from '@/hooks/use-auth-query'
import { createI18nOptions } from '@/i18n/init-options'

import { getOwnerSite, savePricing, siteOwnerKeys } from '../api'
import { OwnerVerificationContext } from '../components/owner-verification-context'
import { PricingPanel } from '../components/pricing-panel'
import type { OwnerSite, PricingResult, SitePrice } from '../types'

vi.mock('../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api')>()),
  getOwnerSite: vi.fn(),
  savePricing: vi.fn(),
}))

function price(group: string, markup: string): SitePrice {
  return {
    id: 1,
    site_id: 1,
    user_id: 0,
    group,
    markup,
    pending_at: 0,
    pending_markup: '0',
    version: 3,
  }
}

const site: OwnerSite = {
  id: 1,
  status: 'active',
  subdomain: 'shop',
  root_domain: 'example.test',
  host: 'shop.example.test',
  base_url: 'https://shop.example.test',
  custom_domain_enabled: false,
  sender_domain_enabled: false,
  seo_index: false,
  brand: { name: 'Shop', logo_url: '', notice: '', support_contact: '' },
  close_execute_at: 0,
  domains: [],
  visibility: {},
  bonus_methods: [],
  pricing_version: 3,
  cost_factor: '0.8',
  pricing_groups: [
    { id: 'fast', names: { en: 'Fast' }, base_ratio: '2' },
    { id: 'basic', names: {}, base_ratio: '0.5' },
  ],
  prices: [price('', '1.25'), price('fast', '2'), price('expired', '8')],
}

function OwnerPricing({ initial }: { initial: OwnerSite }) {
  const query = useAuthQuery({
    queryKey: siteOwnerKeys.site,
    queryFn: getOwnerSite,
    initialData: initial,
  })
  return query.data && <PricingPanel site={query.data} />
}

async function openPanel(initial = site) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  const i18n = i18next.createInstance()
  await i18n.init(createI18nOptions('en', { en: { translation: {} } }))
  render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <OwnerVerificationContext
          value={{ verify: async () => 'proof', verifying: false }}
        >
          <OwnerPricing initial={initial} />
        </OwnerVerificationContext>
      </I18nextProvider>
    </QueryClientProvider>
  )
  return client
}

const defaultField = () => screen.getByLabelText(/Default retail multiplier/)
const save = () => screen.getByRole('button', { name: 'Save prices' })

afterEach(() => {
  cleanup()
  vi.resetAllMocks()
})

it('previews only site groups at their own ratios and sends a cleared override with the edited default', async () => {
  await openPanel()
  expect(screen.getAllByRole('spinbutton')).toHaveLength(3)
  fireEvent.change(defaultField(), { target: { value: '1.5' } })
  expect(screen.getByLabelText('basic')).toHaveAttribute('placeholder', '1.5')
  expect(screen.getByText('0.5 × 0.8 × 1.5 = 0.6x')).toBeInTheDocument()
  const fast = screen.getByLabelText('Fast')
  fireEvent.change(fast, { target: { value: '0' } })
  expect(fast).toHaveAttribute('aria-invalid', 'true')
  expect(save()).toBeDisabled()
  fireEvent.change(fast, { target: { value: '' } })
  expect(screen.getByText('2 × 0.8 × 1.5 = 2.4x')).toBeInTheDocument()
  vi.mocked(savePricing).mockResolvedValue({
    version: 4,
    immediate: ['', 'fast'],
    pending: null,
  })
  vi.mocked(getOwnerSite).mockResolvedValue({
    ...site,
    pricing_version: 4,
    prices: [price('', '1.5')],
  })
  fireEvent.click(save())
  await waitFor(() =>
    expect(savePricing).toHaveBeenCalledWith(
      {
        expected_version: 3,
        default_markup: '1.5',
        group_markups: { fast: '0' },
      },
      'proof'
    )
  )
})

it('retries a missing group list and a failed fetch without treating either as an empty list', async () => {
  vi.mocked(getOwnerSite)
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValue({ ...site, pricing_groups: [] })
  await openPanel({ ...site, pricing_groups: undefined })
  const retry = () => screen.getByRole('button', { name: 'Retry' })
  fireEvent.click(retry())
  await waitFor(() => expect(getOwnerSite).toHaveBeenCalledTimes(1))
  await waitFor(() => expect(retry()).toBeEnabled())
  fireEvent.click(retry())
  expect(
    await screen.findByText('No active billing groups')
  ).toBeInTheDocument()
  expect(screen.getAllByRole('spinbutton')).toHaveLength(1)
})

it('withholds effective multipliers when the supply factor is unavailable', async () => {
  await openPanel({ ...site, cost_factor: '' })
  expect(screen.getByText('Unavailable')).toBeInTheDocument()
  expect(screen.queryByText(/ × .* = /)).not.toBeInTheDocument()
})

it('blocks a dirty draft after a version-only refresh until the owner reloads pricing', async () => {
  const client = await openPanel()
  fireEvent.change(defaultField(), { target: { value: '2' } })
  vi.mocked(getOwnerSite).mockResolvedValue({ ...site, pricing_version: 4 })
  await client.invalidateQueries({ queryKey: siteOwnerKeys.site })
  const reload = await screen.findByRole('button', { name: 'Reload pricing' })
  expect(defaultField()).toHaveValue(2)
  expect(save()).toBeDisabled()
  fireEvent.click(reload)
  expect(defaultField()).toHaveValue(1.25)
  expect(savePricing).not.toHaveBeenCalled()
})

it('keeps edits made during a save and its refetch, then sends only those edits at the acknowledged version', async () => {
  let finishSave!: (value: PricingResult) => void
  let finishRefresh!: (value: OwnerSite) => void
  vi.mocked(savePricing).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finishSave = resolve
      })
  )
  vi.mocked(getOwnerSite).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finishRefresh = resolve
      })
  )
  vi.mocked(getOwnerSite).mockResolvedValue({
    ...site,
    pricing_version: 5,
    prices: [price('', '1.25'), price('fast', '3')],
  })
  await openPanel()
  fireEvent.change(defaultField(), { target: { value: '1.5' } })
  fireEvent.click(save())
  await waitFor(() => expect(savePricing).toHaveBeenCalledTimes(1))
  fireEvent.change(defaultField(), { target: { value: '1.25' } })
  finishSave({ version: 4, immediate: [''], pending: null })
  await waitFor(() => expect(getOwnerSite).toHaveBeenCalledTimes(1))
  fireEvent.change(screen.getByLabelText('Fast'), { target: { value: '3' } })
  finishRefresh({
    ...site,
    pricing_version: 4,
    cost_factor: '0.9',
    prices: [price('', '1.5'), price('fast', '2')],
  })
  await screen.findByText('2 × 0.9 × 3 = 5.4x')
  expect(defaultField()).toHaveValue(1.25)
  vi.mocked(savePricing).mockResolvedValue({
    version: 5,
    immediate: ['fast'],
    pending: null,
  })
  fireEvent.click(save())
  await waitFor(() =>
    expect(savePricing).toHaveBeenLastCalledWith(
      {
        expected_version: 4,
        default_markup: '1.25',
        group_markups: { fast: '3' },
      },
      'proof'
    )
  )
})

it('offers a retry and keeps the draft when refreshing a known catalog fails', async () => {
  const client = await openPanel()
  fireEvent.change(defaultField(), { target: { value: '2' } })
  vi.mocked(getOwnerSite)
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValue(site)
  await client.invalidateQueries({ queryKey: siteOwnerKeys.site })
  const retry = await screen.findByRole('button', { name: 'Retry' })
  expect(save()).toBeDisabled()
  fireEvent.click(retry)
  await waitFor(() => expect(save()).toBeEnabled())
  expect(defaultField()).toHaveValue(2)
})

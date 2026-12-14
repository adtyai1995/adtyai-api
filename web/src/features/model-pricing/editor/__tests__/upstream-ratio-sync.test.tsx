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
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'

import * as pricingApi from '../../api'
import { UpstreamRatioSync } from '../upstream-ratio-sync'

const i18n = createInstance().use(initReactI18next)
const source = 'Example upstream'
const ordinaryPrice = 'tier("base", p * 2 + c * 4)'
const fallbackPrice = 'tier("base", p * 75 + c * 75)'
const clients: QueryClient[] = []

beforeAll(async () => {
  await i18n.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { translation: {} } },
  })
})

beforeEach(() => {
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: () => false,
  }))
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
  )
  vi.spyOn(pricingApi, 'getUpstreamChannels').mockResolvedValue({
    success: true,
    message: '',
    data: [{ id: 7, name: source, base_url: 'https://example.net', status: 1 }],
  })
  vi.spyOn(pricingApi, 'getModelPricing').mockResolvedValue({
    entries: [],
    options: {},
    empty_version: 'empty',
  })
  vi.spyOn(pricingApi, 'fetchUpstreamRatios').mockResolvedValue({
    success: true,
    message: '',
    data: {
      prices: {
        'ordinary-model': {
          current: {},
          upstreams: {
            [source]: {
              billing_mode: 'tiered_expr',
              billing_expr: ordinaryPrice,
            },
          },
        },
        'placeholder-model': {
          current: {},
          upstreams: {
            [source]: {
              billing_mode: 'tiered_expr',
              billing_expr: fallbackPrice,
            },
          },
        },
      },
      differences: {
        'ordinary-model': {
          billing_expr: {
            current: null,
            upstreams: { [source]: ordinaryPrice },
            confidence: { [source]: true },
          },
        },
        'placeholder-model': {
          billing_expr: {
            current: null,
            upstreams: { [source]: fallbackPrice },
            confidence: { [source]: false },
          },
        },
      },
      test_results: [{ name: source, status: 'success' }],
    },
  })
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

async function loadPrices() {
  const user = userEvent.setup()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <UpstreamRatioSync />
      </QueryClientProvider>
    </I18nextProvider>
  )

  await user.click(screen.getByRole('button', { name: 'Select price sources' }))
  const picker = await screen.findByRole('dialog', {
    name: 'Select price sources',
  })
  await user.click(
    await within(picker).findByRole('checkbox', { name: `Select ${source}` })
  )
  await user.click(
    within(picker).getByRole('button', { name: 'Confirm Selection' })
  )
  const ordinary = await screen.findByRole('checkbox', {
    name: `Select price for ordinary-model from ${source}`,
  })
  const placeholder = screen.getByRole('checkbox', {
    name: `Select price for placeholder-model from ${source}`,
  })
  return { user, ordinary, placeholder }
}

it('excludes low-confidence prices from source bulk selection', async () => {
  const { user, ordinary, placeholder } = await loadPrices()

  await user.click(
    screen.getByRole('checkbox', { name: `Select all prices from ${source}` })
  )

  expect(ordinary).toBeChecked()
  expect(placeholder).not.toBeChecked()
  expect(placeholder).toBeEnabled()
})

it('flags an individually selected low-confidence price in its confirmation row', async () => {
  const { user, ordinary, placeholder } = await loadPrices()
  expect(screen.getByText('Verify upstream pricing')).toBeVisible()
  await user.click(ordinary)
  await user.click(placeholder)
  expect(placeholder).toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Apply Sync' }))

  const preview = await screen.findByRole('alertdialog', {
    name: 'Preview price changes',
  })
  const placeholderRow = within(preview).getByRole('row', {
    name: /placeholder-model/,
  })
  const ordinaryRow = within(preview).getByRole('row', {
    name: /ordinary-model/,
  })
  expect(
    within(placeholderRow).getByText('Verify upstream pricing')
  ).toBeVisible()
  expect(within(ordinaryRow).queryByText('Verify upstream pricing')).toBeNull()
  expect(
    within(preview).getByRole('button', { name: 'Confirm Changes' })
  ).toBeEnabled()
})

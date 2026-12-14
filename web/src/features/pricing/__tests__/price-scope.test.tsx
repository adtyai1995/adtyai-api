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
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it, onTestFinished, vi } from 'vitest'

import { api } from '@/lib/api'

import { Pricing } from '..'
import { ModelDetails } from '../components/model-details'
import { usePricingData } from '../hooks/use-pricing-data'
import type { PricingData } from '../types'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

async function renderPricing(
  scope: Pick<
    PricingData,
    'price_scope' | 'team_group_ratio' | 'team_price_unavailable'
  >,
  url = '/pricing?sort=input-price-low'
) {
  const base = { quota_type: 0, model_ratio: 1, completion_ratio: 2 }
  const data = {
    success: true,
    ...scope,
    group_ratio: { a: 2, b: 1.5 },
    usable_group: { a: 'Alpha', b: 'Beta' },
    data: [
      {
        ...base,
        id: 1,
        model_name: 'A',
        enable_groups: ['a'],
        group_ratio: { a: 2.5 },
      },
      { ...base, id: 2, model_name: 'B', enable_groups: ['b'] },
    ],
  }
  const get = vi.spyOn(api, 'get').mockResolvedValue({ data })
  const client = new QueryClient()
  onTestFinished(() => client.clear())
  client.setQueryData(['status'], {})
  client.setQueryData(['notice'], { success: true, data: '' })
  const root = createRootRoute()
  const router = createRouter({
    routeTree: root.addChildren([
      createRoute({
        getParentRoute: () => root,
        path: 'pricing/',
        component: Pricing,
      }),
      createRoute({
        getParentRoute: () => root,
        path: 'pricing/$modelId/',
        component: ModelDetails,
      }),
    ]),
    history: createMemoryHistory({ initialEntries: [url] }),
  })
  const i18n = createInstance()
  await i18n.init({ lng: 'cimode' })
  vi.stubGlobal('scrollTo', vi.fn())
  vi.stubGlobal('matchMedia', () =>
    Object.assign(new EventTarget(), { matches: false })
  )
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByText('A')
  return { user: userEvent.setup(), get }
}

const member = {
  price_scope: 'personal',
  team_group_ratio: { a: 0.5, b: 1 },
} as const

it('switches ratios and price order locally, then restores the model-specific default', async () => {
  const { user, get } = await renderPricing(member)
  const firstRow = () => screen.getAllByRole('row')[1]
  const personal = screen.getByRole('button', {
    name: 'Personal Key',
    pressed: true,
  })
  expect(firstRow()).toHaveTextContent(/^B.*Input3/)
  expect(screen.getByRole('row', { name: /A.*Input/ })).toHaveTextContent(
    'Input5'
  )
  await user.click(screen.getByRole('button', { name: 'Team Key' }))
  expect(screen.getByRole('button', { name: /Alpha\s*x0\.5/ })).toBeVisible()
  expect(firstRow()).toHaveTextContent(/^A.*Input1/)
  await user.keyboard('{ArrowLeft}{Enter}')
  expect(personal).toHaveAttribute('aria-pressed', 'true')
  expect(screen.getByRole('row', { name: /A.*Input/ })).toHaveTextContent(
    'Input5'
  )
  expect(get).toHaveBeenCalledTimes(1)
  expect(get).toHaveBeenCalledWith('/api/pricing', {
    params: undefined,
    signal: expect.any(AbortSignal),
  })
})

it('shares the team quote across a group filter, card and detail drawer', async () => {
  const { user, get } = await renderPricing(member)
  await user.click(screen.getByRole('button', { name: 'Team Key' }))
  await user.click(screen.getByRole('button', { name: /Alpha\s*x0\.5/ }))
  await user.click(await screen.findByRole('button', { name: 'Card view' }))
  expect(screen.getByText('$1')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const drawer = within(await screen.findByRole('dialog'))
  expect(drawer.getByRole('row', { name: /Alpha/ })).toHaveTextContent('0.5x$1')
  await user.click(drawer.getByRole('button', { name: 'Personal Key' }))
  expect(drawer.getByRole('row', { name: /Alpha/ })).toHaveTextContent('2.5x$5')
  expect(get).toHaveBeenLastCalledWith('/api/pricing', {
    params: { group: 'a' },
    signal: expect.any(AbortSignal),
  })
})

it('labels a team-only direct detail page without overriding its default model ratio', async () => {
  await renderPricing({ price_scope: 'team' }, '/pricing/A')
  expect(screen.getByText('Team Key')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Team Key' })).toBeNull()
  expect(screen.queryByText('Personal Key')).toBeNull()
  expect(screen.getByRole('row', { name: /Alpha/ })).toHaveTextContent('2.5x$5')
})

it('shows no key controls when only personal pricing is returned', async () => {
  await renderPricing({ price_scope: 'personal' })
  expect(screen.queryByText(/^(Personal|Team) Key$/)).toBeNull()
})

it('keeps personal prices visible when team prices are unavailable', async () => {
  await renderPricing({ price_scope: 'personal', team_price_unavailable: true })
  expect(
    screen.getByText('Showing personal prices. Team pricing is unavailable.')
  ).toBeVisible()
  expect(screen.getByRole('row', { name: /A.*Input/ })).toHaveTextContent(
    'Input5'
  )
  expect(screen.queryByRole('button', { name: 'Team Key' })).toBeNull()
})

it('does not reuse a pending team quote when prices are reset after leaving', async () => {
  const client = new QueryClient()
  client.setQueryData(['status'], {})
  const original = api.defaults.adapter
  let finishOldRequest!: () => void
  const pending = new Promise<void>((resolve) => {
    finishOldRequest = resolve
  })
  onTestFinished(() => {
    finishOldRequest()
    api.defaults.adapter = original
    client.clear()
  })
  let requests = 0
  api.defaults.adapter = async (config) => {
    const beforeLeave = ++requests === 1
    if (beforeLeave) await pending
    return {
      config,
      status: 200,
      statusText: 'OK',
      headers: {},
      data: {
        success: true,
        data: [],
        group_ratio: { a: 2 },
        ...(beforeLeave ? member : { price_scope: 'personal' }),
      },
    }
  }
  const { result } = renderHook(() => usePricingData(true, 'a'), {
    wrapper: ({ children }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  })
  await waitFor(() => expect(requests).toBe(1))
  await act(async () => {
    const refreshed = client.resetQueries({ queryKey: ['pricing'] })
    finishOldRequest()
    await refreshed
  })
  await waitFor(() => expect(result.current.hasData).toBe(true))
  expect(result.current.priceScope.onChange).toBeUndefined()
  expect(result.current.groupRatio).toEqual({ a: 2 })
})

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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { asOptionalBoolean } from '@/lib/route-search'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { PricingToolbar } from '../components/pricing-toolbar'
import { useFilters } from '../hooks/use-filters'
import { formatPrice } from '../lib/price'
import type { PricingModel } from '../types'

const model: PricingModel = {
  id: 1,
  model_name: 'standard-token-model',
  quota_type: 0,
  model_ratio: 2,
  completion_ratio: 3,
  enable_groups: ['retail'],
  group_ratio: { retail: 1.5 },
}

function LegacyPricingPage() {
  const filters = useFilters([model])

  return (
    <>
      <output aria-label='Listed price'>
        {formatPrice(
          model,
          'input',
          filters.tokenUnit,
          filters.showRechargePrice,
          0.5,
          1
        )}
      </output>
      <PricingToolbar
        filteredCount={1}
        sortBy={filters.sortBy}
        onSortChange={filters.setSortBy}
        tokenUnit={filters.tokenUnit}
        onTokenUnitChange={filters.setTokenUnit}
        showRechargePrice={filters.showRechargePrice}
        onRechargePriceChange={filters.setShowRechargePrice}
        viewMode={filters.viewMode}
        onViewModeChange={filters.setViewMode}
        quotaTypeFilter={filters.quotaTypeFilter}
        endpointTypeFilter={filters.endpointTypeFilter}
        vendorFilter={filters.vendorFilter}
        groupFilter={filters.groupFilter}
        tagFilter={filters.tagFilter}
        onQuotaTypeChange={filters.setQuotaTypeFilter}
        onEndpointTypeChange={filters.setEndpointTypeFilter}
        onVendorChange={filters.setVendorFilter}
        onGroupChange={filters.setGroupFilter}
        onTagChange={filters.setTagFilter}
        vendors={[]}
        groups={[]}
        tags={[]}
        models={[model]}
        hasActiveFilters={filters.hasActiveFilters}
        activeFilterCount={filters.activeFilterCount}
        onClearFilters={filters.clearFilters}
      />
    </>
  )
}

describe('public pricing controls with legacy recharge URLs', () => {
  const i18n = createInstance()
  const originalConfig = useSystemConfigStore.getState().config

  beforeEach(async () => {
    await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
    vi.stubGlobal('scrollTo', vi.fn())
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }))
    useSystemConfigStore.getState().setConfig({
      currency: { ...originalConfig.currency, quotaDisplayType: 'USD' },
    })
  })

  afterEach(() => {
    cleanup()
    useSystemConfigStore.getState().setConfig(originalConfig)
    localStorage.clear()
    vi.unstubAllGlobals()
  })

  function renderLegacyUrl() {
    const rootRoute = createRootRoute()
    const pricingRoute = createRoute({
      getParentRoute: () => rootRoute,
      path: 'pricing',
    })
    const indexRoute = createRoute({
      getParentRoute: () => pricingRoute,
      path: '/',
      validateSearch: (search: Record<string, unknown>) => ({
        rechargePrice: asOptionalBoolean(search.rechargePrice),
      }),
      component: LegacyPricingPage,
    })
    const router = createRouter({
      routeTree: rootRoute.addChildren([
        pricingRoute.addChildren([indexRoute]),
      ]),
      history: createMemoryHistory({
        initialEntries: ['/pricing/?rechargePrice=true'],
      }),
    })
    return render(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <RouterProvider router={router} />
        </TooltipProvider>
      </I18nextProvider>
    )
  }

  it('shows the actual standard price when opened with rechargePrice=true', async () => {
    renderLegacyUrl()

    expect((await screen.findByLabelText('Listed price')).textContent).toBe(
      '$6'
    )
  })

  it('offers token units without a standard/recharge price toggle', async () => {
    renderLegacyUrl()

    await screen.findByLabelText('Listed price')
    expect(screen.queryByLabelText('Price display mode')).toBeNull()
    expect(screen.getByLabelText('Token unit')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Recharge' })).toBeNull()
  })
})

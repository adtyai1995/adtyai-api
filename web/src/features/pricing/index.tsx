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
import { useSearch } from '@tanstack/react-router'
import { useCallback, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { PageTransition } from '@/components/page-transition'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  LoadingSkeleton,
  EmptyState,
  PricingTable,
  PricingToolbar,
  ModelCardGrid,
  ModelDetailsDrawer,
} from './components'
import { PriceScopeSelector } from './components/price-scope-selector'
import { EXCLUDED_GROUPS, VIEW_MODES } from './constants'
import { useFilters } from './hooks/use-filters'
import {
  resolvePricingDisplayGroup,
  usePricingData,
} from './hooks/use-pricing-data'

export function Pricing() {
  const { t } = useTranslation()
  const { compare } = useGroupDisplay()
  const [selectedModelName, setSelectedModelName] = useState<string | null>(
    null
  )

  const search = useSearch({ from: '/pricing/' })
  const [explicitGroup, setExplicitGroup] = useState<string | undefined>(
    () => search.group
  )
  const displayGroup = resolvePricingDisplayGroup(explicitGroup)

  const {
    models,
    vendors,
    priceScope,
    groupRatio,
    usableGroup,
    endpointMap,
    hasData,
    isLoading,
    isFetching,
    isError,
    error,
    refetch,
    priceRate,
    usdExchangeRate,
  } = usePricingData(true, displayGroup)
  const hasCatalogData = hasData ?? Boolean(models && models.length > 0)
  const hasError = Boolean(isError || error)

  // Groups the viewer can pick; include every allowed group from usableGroup
  // and groupRatio while excluding empty/auto pseudo-groups.
  const availableGroups = useMemo(() => {
    const seen = new Set<string>()
    for (const g of Object.keys(usableGroup || {})) {
      if (!EXCLUDED_GROUPS.includes(g)) seen.add(g)
    }
    for (const g of Object.keys(groupRatio || {})) {
      if (!EXCLUDED_GROUPS.includes(g)) seen.add(g)
    }
    return [...seen].sort(compare)
  }, [compare, groupRatio, usableGroup])

  const groupControl = useMemo(
    () => ({ value: explicitGroup, onChange: setExplicitGroup }),
    [explicitGroup]
  )

  const {
    searchInput,
    sortBy,
    vendorFilter,
    groupFilter,
    quotaTypeFilter,
    endpointTypeFilter,
    tagFilter,
    tokenUnit,
    viewMode,
    showRechargePrice,
    setSearchInput,
    setSortBy,
    setVendorFilter,
    setGroupFilter,
    setQuotaTypeFilter,
    setEndpointTypeFilter,
    setTagFilter,
    setTokenUnit,
    setViewMode,
    setShowRechargePrice,
    filteredModels,
    hasActiveFilters,
    activeFilterCount,
    availableTags,
    clearFilters,
    clearSearch,
  } = useFilters(models || [], availableGroups, groupControl)

  const handleModelClick = useCallback((modelName: string) => {
    setSelectedModelName(modelName)
  }, [])

  const selectedModel = useMemo(
    () =>
      selectedModelName
        ? (models || []).find(
            (model) => model.model_name === selectedModelName
          ) || null
        : null,
    [models, selectedModelName]
  )

  const handleClearAll = useCallback(() => {
    clearFilters()
    clearSearch()
  }, [clearFilters, clearSearch])

  const renderPricingContent = () => {
    if (filteredModels.length === 0) {
      return (
        <EmptyState
          searchQuery={searchInput}
          hasActiveFilters={hasActiveFilters}
          onClearFilters={handleClearAll}
        />
      )
    }

    if (viewMode === VIEW_MODES.CARD) {
      return (
        <ModelCardGrid
          models={filteredModels}
          onModelClick={handleModelClick}
          priceRate={priceRate}
          usdExchangeRate={usdExchangeRate}
          tokenUnit={tokenUnit}
          showRechargePrice={showRechargePrice}
          selectedGroup={groupFilter}
          usableGroups={availableGroups}
          usableGroup={usableGroup}
        />
      )
    }

    return (
      <PricingTable
        models={filteredModels}
        priceRate={priceRate}
        usdExchangeRate={usdExchangeRate}
        tokenUnit={tokenUnit}
        showRechargePrice={showRechargePrice}
        selectedGroup={groupFilter}
        onModelClick={handleModelClick}
        usableGroups={availableGroups}
        usableGroup={usableGroup}
      />
    )
  }

  if (isLoading || (isFetching && !hasCatalogData)) {
    return (
      <PublicLayout showMainContainer={false}>
        <div className='mx-auto w-full max-w-[1180px] px-5 pt-[104px] pb-16 sm:px-10'>
          <LoadingSkeleton viewMode={viewMode} />
        </div>
      </PublicLayout>
    )
  }

  if (hasError && !hasCatalogData) {
    return (
      <PublicLayout showMainContainer={false}>
        <div className='mx-auto w-full max-w-[1180px] px-5 pt-[104px] pb-16 sm:px-10'>
          <ErrorState
            title={t('Failed to load models')}
            description={getServerErrorMessage(
              error,
              t('Failed to load models')
            )}
            onRetry={() => void refetch?.()}
          />
        </div>
      </PublicLayout>
    )
  }

  return (
    <PublicLayout showMainContainer={false}>
      <div className='relative'>
        <PageTransition className='relative mx-auto w-full max-w-[1180px] px-5 pt-[104px] pb-16 sm:px-10'>
          <header className='mb-8 flex flex-wrap items-end justify-between gap-4'>
            <div className='max-w-2xl'>
              <h1 className='text-[40px] leading-[1.08] font-extrabold tracking-[-0.03em] sm:text-[48px]'>
                {t('Model Square')}
              </h1>
              <p className='text-muted-foreground mt-3 text-[15px] leading-relaxed'>
                {t('This site currently has {{count}} models enabled', {
                  count: models?.length || 0,
                })}
              </p>
            </div>
            <PriceScopeSelector {...priceScope} />
          </header>

          <main className='min-w-0 space-y-5'>
            <PricingToolbar
              searchValue={searchInput}
              onSearchChange={setSearchInput}
              onSearchClear={clearSearch}
              searchPlaceholder={t(
                'Search model name, provider, endpoint, or tag...'
              )}
              filteredCount={filteredModels.length}
              totalCount={models?.length}
              sortBy={sortBy}
              onSortChange={setSortBy}
              tokenUnit={tokenUnit}
              onTokenUnitChange={setTokenUnit}
              showRechargePrice={showRechargePrice}
              onRechargePriceChange={setShowRechargePrice}
              viewMode={viewMode}
              onViewModeChange={setViewMode}
              quotaTypeFilter={quotaTypeFilter}
              endpointTypeFilter={endpointTypeFilter}
              vendorFilter={vendorFilter}
              groupFilter={groupFilter}
              tagFilter={tagFilter}
              onQuotaTypeChange={setQuotaTypeFilter}
              onEndpointTypeChange={setEndpointTypeFilter}
              onVendorChange={setVendorFilter}
              onGroupChange={setGroupFilter}
              onTagChange={setTagFilter}
              vendors={vendors || []}
              groups={availableGroups}
              groupRatios={groupRatio}
              usableGroup={usableGroup}
              tags={availableTags}
              models={models || []}
              hasActiveFilters={hasActiveFilters}
              activeFilterCount={activeFilterCount}
              onClearFilters={clearFilters}
            />

            {renderPricingContent()}
          </main>

          {selectedModel && (
            <ModelDetailsDrawer
              open={Boolean(selectedModel)}
              onOpenChange={(open) => {
                if (!open) setSelectedModelName(null)
              }}
              model={selectedModel}
              priceScope={priceScope}
              groupRatio={groupRatio || {}}
              usableGroup={usableGroup || {}}
              endpointMap={
                (endpointMap as Record<
                  string,
                  { path?: string; method?: string }
                >) || {}
              }
              priceRate={priceRate ?? 1}
              usdExchangeRate={usdExchangeRate ?? 1}
              tokenUnit={tokenUnit}
              showRechargePrice={showRechargePrice}
              selectedGroup={groupFilter}
            />
          )}
        </PageTransition>
      </div>
    </PublicLayout>
  )
}

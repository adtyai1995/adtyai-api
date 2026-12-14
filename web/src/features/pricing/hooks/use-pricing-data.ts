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
import { useMemo, useState } from 'react'

import { useAuthQuery } from '@/hooks/use-auth-query'
import { useStatus } from '@/hooks/use-status'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getPricing, pricingDisplayGroupParam } from '../api'
import { FILTER_ALL } from '../constants'
import type {
  PriceScope,
  PriceScopeControl,
  PricingData,
  PricingModel,
} from '../types'

/**
 * Group used to fetch a price list adjusted for the current display group
 * (ISS-R3-0009). When no explicit group filter is chosen (or "all" is selected),
 * omit `?group=` so `/api/pricing` safely applies the viewer's allowed group
 * without rejecting subsites that exclude "default".
 */
export function resolvePricingDisplayGroup(
  explicitGroup?: string
): string | undefined {
  if (!explicitGroup || explicitGroup === FILTER_ALL) return undefined
  return pricingDisplayGroupParam(explicitGroup)
}

let pricedModels: PricingModel[] = []
let pricedFrom: PricingData | undefined

function modelsFromPricing(data: PricingData | undefined): PricingModel[] {
  if (!Array.isArray(data?.data)) return []
  if (
    pricedFrom?.data === data.data &&
    pricedFrom.vendors === data.vendors &&
    pricedFrom.group_ratio === data.group_ratio
  ) {
    return pricedModels
  }
  const groupRatio = data.group_ratio
  const vendors = new Map(data.vendors?.map((vendor) => [vendor.id, vendor]))
  pricedModels = data.data.map((model) => {
    const vendor = model.vendor_id ? vendors.get(model.vendor_id) : undefined
    return {
      ...model,
      key: model.model_name,
      vendor_name: vendor?.name,
      vendor_icon: vendor?.icon,
      vendor_description: vendor?.description,
      group_ratio: model.group_ratio ?? groupRatio,
    }
  })
  pricedFrom = data
  return pricedModels
}

export function usePricingData(enabled = true, displayGroup?: string) {
  const { status } = useStatus()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [selection, setSelection] = useState<{
    userId: number | undefined
    scope: PriceScope
  }>()
  const groupParam = pricingDisplayGroupParam(displayGroup)

  const { data, isLoading, isFetching, isError, error, refetch } = useAuthQuery(
    {
      queryKey: groupParam ? ['pricing', groupParam] : ['pricing'],
      queryFn: async ({ signal }) =>
        requireServerSuccess(await getPricing(groupParam, signal)),
      staleTime: 5 * 60 * 1000,
      enabled,
    }
  )
  const hasData = Array.isArray(data?.data)

  // Ensure rates never reach zero to prevent division errors
  const priceRate = useMemo(() => {
    const raw = Number(status?.price)
    return Number.isFinite(raw) && raw > 0 ? Math.max(raw, 0.001) : 1
  }, [status?.price])
  const usdExchangeRate = useMemo(() => {
    const raw = Number(status?.usd_exchange_rate)
    return Number.isFinite(raw) && raw > 0 ? Math.max(raw, 0.001) : priceRate
  }, [status?.usd_exchange_rate, priceRate])

  // The default quote already includes model-specific ratios, even for
  // team-only accounts. Only an alternate team quote replaces both levels.
  const defaultScope = data?.price_scope ?? 'personal'
  const canSwitch = defaultScope === 'personal' && !!data?.team_group_ratio
  const priceScope: PriceScopeControl = {
    teamUnavailable: data?.team_price_unavailable,
    value:
      canSwitch && selection && selection.userId === userId
        ? selection.scope
        : defaultScope,
    onChange: canSwitch
      ? (scope) => setSelection({ userId, scope })
      : undefined,
  }
  const teamRatio =
    canSwitch && priceScope.value === 'team' ? data.team_group_ratio : undefined
  const defaultModels = useMemo(() => modelsFromPricing(data), [data])
  const models = useMemo(() => {
    if (!teamRatio) return defaultModels
    return defaultModels.map((model) => ({ ...model, group_ratio: teamRatio }))
  }, [defaultModels, teamRatio])

  return {
    models,
    vendors: data?.vendors ?? [],
    priceScope,
    groupRatio: teamRatio ?? data?.group_ratio ?? {},
    usableGroup: data?.usable_group ?? {},
    endpointMap: data?.supported_endpoint ?? {},
    hasData,
    isLoading,
    isFetching,
    isError: isError || Boolean(error),
    error,
    refetch,
    priceRate,
    usdExchangeRate,
  }
}

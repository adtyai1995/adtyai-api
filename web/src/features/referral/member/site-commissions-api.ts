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
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { OfficialCommissionStateAmount } from './commission-states'

export type SiteCommission = {
  site_id?: number
  id: number
  trade_no: string
  display_ref?: string
  status: string
  face_usd?: string
  amount_usd: string
  rate: string
  clawed_usd: string
  converted_usd: string
  converted_clawed_usd?: string
  withdrawn_usd: string
  frozen_usd?: string
  pending_withdrawal_usd?: string
  withdrawable_usd?: string
  recovery_usd?: string
  observation_days?: number
  covered_at?: number
  available_at: number
  created_at?: number
  official_states?: OfficialCommissionStateAmount[]
}

type ApiResponse<T> = { success: boolean; data: T }

export type SiteCommissionListResult = {
  items: SiteCommission[]
  netWithdrawableBySite: Record<string, string>
  pendingNegativeBySite: Record<string, string>
}

export const siteCommissionsQueryKey = ['adty-site-commissions'] as const

export async function listSiteCommissions(): Promise<SiteCommissionListResult> {
  const res = await api.get<
    ApiResponse<{
      items?: SiteCommission[]
      net_withdrawable_by_site?: Record<string, string>
      pending_negative_by_site?: Record<string, string>
    }>
  >('/api/adty/site-commissions')
  if (!res?.data) {
    return { items: [], netWithdrawableBySite: {}, pendingNegativeBySite: {} }
  }
  const data = requireServerSuccess(res.data).data
  return {
    items: data.items ?? [],
    netWithdrawableBySite: data.net_withdrawable_by_site ?? {},
    pendingNegativeBySite: data.pending_negative_by_site ?? {},
  }
}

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

import type {
  OwnerCustomer,
  OwnerCustomerDetail,
  OwnerLog,
  OwnerPage,
  OwnerPartnerEarningItem,
  OwnerPartnerOverview,
  OwnerPartnerSiteItem,
  OwnerTopUp,
} from '../types'
import { BASE, OWNER_PAGE_SIZE, proofHeaders, type ApiResponse } from './shared'

export async function getOwnerCustomers(
  p: number
): Promise<OwnerPage<OwnerCustomer>> {
  const res = await api.get<ApiResponse<OwnerPage<OwnerCustomer>>>(
    `${BASE}/customers`,
    { params: { p, page_size: OWNER_PAGE_SIZE } }
  )
  return requireServerSuccess(res.data).data
}

/** Exact match on the full username or email; rate limited per hour. */
export async function lookupOwnerCustomer(q: string): Promise<OwnerCustomer> {
  const res = await api.get<ApiResponse<OwnerCustomer>>(
    `${BASE}/customers/lookup`,
    { params: { q } }
  )
  return requireServerSuccess(res.data).data
}

export async function getOwnerCustomer(
  id: number
): Promise<OwnerCustomerDetail> {
  const res = await api.get<ApiResponse<OwnerCustomerDetail>>(
    `${BASE}/customers/${id}`
  )
  return requireServerSuccess(res.data).data
}

export async function getOwnerCustomerLogs(
  id: number,
  p: number
): Promise<OwnerPage<OwnerLog>> {
  const res = await api.get<ApiResponse<OwnerPage<OwnerLog>>>(
    `${BASE}/customers/${id}/logs`,
    { params: { p, page_size: OWNER_PAGE_SIZE } }
  )
  return requireServerSuccess(res.data).data
}

export async function getOwnerCustomerTopUps(
  id: number,
  p: number
): Promise<OwnerPage<OwnerTopUp>> {
  const res = await api.get<ApiResponse<OwnerPage<OwnerTopUp>>>(
    `${BASE}/customers/${id}/topups`,
    { params: { p, page_size: OWNER_PAGE_SIZE } }
  )
  return requireServerSuccess(res.data).data
}

export type OwnerCustomerPasswordResult = {
  user_id: number
  username: string
  generated_password?: string
}

/** Proof: action `customer.password`, target = customer id. */
export async function resetOwnerCustomerPassword(
  customerId: number,
  payload: {
    password?: string
    random?: boolean
    length?: number
    reason: string
  },
  proofToken: string
): Promise<OwnerCustomerPasswordResult> {
  const res = await api.post<ApiResponse<OwnerCustomerPasswordResult>>(
    `${BASE}/customers/${customerId}/password`,
    payload,
    proofHeaders(proofToken)
  )
  return requireServerSuccess(res.data).data
}

export async function reportCustomer(
  userId: number,
  reason: string
): Promise<void> {
  const res = await api.post<ApiResponse<unknown>>(`${BASE}/report`, {
    user_id: userId,
    reason,
  })
  requireServerSuccess(res.data)
}

export async function getOwnerPartnerOverview(): Promise<OwnerPartnerOverview> {
  const res = await api.get<ApiResponse<OwnerPartnerOverview>>(
    `${BASE}/partner/overview`
  )
  return requireServerSuccess(res.data).data
}

export async function getOwnerPartnerSites(
  page = 1,
  pageSize = OWNER_PAGE_SIZE
): Promise<OwnerPage<OwnerPartnerSiteItem>> {
  const res = await api.get<ApiResponse<OwnerPage<OwnerPartnerSiteItem>>>(
    `${BASE}/partner/sites`,
    { params: { p: page, page_size: pageSize } }
  )
  return requireServerSuccess(res.data).data
}

export async function getOwnerPartnerEarnings(
  page = 1,
  pageSize = OWNER_PAGE_SIZE
): Promise<OwnerPage<OwnerPartnerEarningItem>> {
  const res = await api.get<ApiResponse<OwnerPage<OwnerPartnerEarningItem>>>(
    `${BASE}/partner/earnings`,
    { params: { p: page, page_size: pageSize } }
  )
  return requireServerSuccess(res.data).data
}

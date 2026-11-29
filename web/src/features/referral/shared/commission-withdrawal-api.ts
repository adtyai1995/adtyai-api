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
import { OWNER_PAGE_SIZE, SITE_OWNER_BASE } from '@/lib/adty-query-keys'
import { api, securityProofConfig, type ApiResponse } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export type SiteInviteCommissionWithdrawal = {
  site_id?: number
  id: number
  user_id: number
  username?: string
  created_at?: number
  legacy_decision_by?: number
  legacy_decision_at?: number
  reviewed_by?: number
  reviewed_at?: number
  paid_by?: number
  paid_at?: number
  failure_by?: number
  failure_at?: number
  can_cancel: boolean
  cancel_deadline: number
  cancel_reason: string
  amount_usd: string
  fee_usd: string
  net_usd: string
  method: string
  network: string
  account_no: string
  account_name: string
  qr_image_url: string
  status: string
  payout_amount: string
  payout_currency: string
  tx_id: string
  proof_note: string
  reject_reason: string
}

const CLOSED_SITE_COMMISSION_PATH =
  '/api/user/admin/referral/closed-site-withdrawals'
const OWNER_COMMISSION_PATH = `${SITE_OWNER_BASE}/commission-withdrawals`

function commissionPath(closed: boolean) {
  return closed ? CLOSED_SITE_COMMISSION_PATH : OWNER_COMMISSION_PATH
}

export async function getOwnerCommissionWithdrawals(
  page: number,
  status: string,
  closed = false
) {
  const res = await api.get<
    ApiResponse<{ items: SiteInviteCommissionWithdrawal[]; total: number }>
  >(commissionPath(closed), {
    params: { p: page, page_size: OWNER_PAGE_SIZE, status },
  })
  return requireServerSuccess(res.data).data
}

/** Approves or rejects a pending invite-commission withdrawal. */
export async function reviewOwnerCommissionWithdrawal(
  id: number,
  approve: boolean,
  reason: string,
  closed = false,
  proofToken?: string
): Promise<void> {
  const res = await api.post<ApiResponse<{ reviewed: boolean }>>(
    `${commissionPath(closed)}/${id}/review`,
    { approve, reason },
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  requireServerSuccess(res.data)
}

/** Marks an approved closed-site commission withdrawal as payout-failed. */
export async function failClosedSiteCommissionWithdrawal(
  id: number,
  reason: string,
  proofToken: string
): Promise<void> {
  const res = await api.post<ApiResponse<{ reviewed: boolean }>>(
    `${CLOSED_SITE_COMMISSION_PATH}/${id}/failed`,
    { approve: false, reason },
    securityProofConfig(proofToken)
  )
  requireServerSuccess(res.data)
}

export async function markOwnerCommissionWithdrawalPaid(
  id: number,
  txId: string,
  proof: string,
  closed = false,
  proofToken?: string
): Promise<void> {
  const res = await api.post<ApiResponse<{ paid: boolean }>>(
    `${commissionPath(closed)}/${id}/paid`,
    { tx_id: txId, proof },
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  requireServerSuccess(res.data)
}

/** Uploads a payout proof image (PNG, JPEG or WebP, up to 5 MB) for an owner site. */
export async function uploadOwnerCommissionProof(file: File): Promise<string> {
  const form = new FormData()
  form.append('file', file)
  form.append('purpose', 'payment_proof')
  const res = await api.post<ApiResponse<{ url: string }>>(
    `${SITE_OWNER_BASE}/withdrawals/qr`,
    form
  )
  return requireServerSuccess(res.data).data.url
}

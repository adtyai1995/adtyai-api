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
import { EPAY_CHANNELS_QUERY_KEY } from '@/lib/adty-query-keys'
import { api, securityProofConfig } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

type ApiResponse<T> = { success: boolean; message?: string; data: T }

export type EpayMethodConfig = {
  method: 'alipay' | 'wxpay'
  /** Name customers see on the wallet button, for example Alipay 1. */
  display_name?: string
  type_code: string
  min_cny: string
  max_cny: string
  daily_limit_cny: string
  return_type?: string
  enabled: boolean
}

export type EpaySignType = 'MD5' | 'RSA'

export type EpayChannel = {
  id: number
  name: string
  gateway_url: string
  merchant_id: string
  sign_type: EpaySignType
  platform_public_key?: string
  priority: number
  weight: number
  order_mode: 'api' | 'submit'
  probe_mode: string
  status: 'enabled' | 'maintenance' | 'disabled' | 'revoked'
  status_reason: string
  unpaid_streak: number
  unpaid_threshold: number
  has_key: boolean
  has_merchant_private_key?: boolean
  has_platform_public_key?: boolean
  credential_decrypt_error?: boolean
  today_cny: Record<string, string>
  order_count?: number
  scene_names?: string[]
  methods: EpayMethodConfig[]
}

export type EpayChannelInput = Omit<
  EpayChannel,
  | 'id'
  | 'status'
  | 'status_reason'
  | 'unpaid_streak'
  | 'has_key'
  | 'has_merchant_private_key'
  | 'has_platform_public_key'
  | 'credential_decrypt_error'
  | 'today_cny'
  | 'order_count'
  | 'scene_names'
> & {
  merchant_key: string
  merchant_private_key: string
  platform_public_key: string
}

export type EpayChannelDeleteResult = {
  id: number
  name: string
  updated_scenes: number
  disabled_scenes: number
}

export type EpayChannelReplaceInput = {
  target_channel_id?: number
  new_channel?: EpayChannelInput
  delete_old: boolean
  enable_target: boolean
}

export type EpayChannelReplaceResult = {
  old_id: number
  old_name: string
  new_id: number
  new_name: string
  deleted_old: boolean
  updated_scenes: number
}

export type EpayTestResult = {
  method: string
  ok: boolean
  return_type: string
  disabled: boolean
  message: string
}

export const epayChannelsQueryKey = EPAY_CHANNELS_QUERY_KEY

export async function getEpayChannels(): Promise<EpayChannel[]> {
  const res = await api.get<ApiResponse<EpayChannel[]>>(
    '/api/adty/admin/epay/channels'
  )
  return requireServerSuccess(res.data).data ?? []
}

export async function saveEpayChannel(
  id: number | null,
  input: EpayChannelInput,
  proofToken?: string
) {
  const config = proofToken ? securityProofConfig(proofToken) : undefined
  const res = id
    ? await api.put<ApiResponse<null>>(
        `/api/adty/admin/epay/channels/${id}`,
        input,
        config
      )
    : await api.post<ApiResponse<{ id: number }>>(
        '/api/adty/admin/epay/channels',
        input,
        config
      )
  requireServerSuccess(res.data)
}

export async function deleteEpayChannel(
  id: number,
  proofToken?: string
): Promise<EpayChannelDeleteResult | null> {
  const res = await api.delete<ApiResponse<EpayChannelDeleteResult | null>>(
    `/api/adty/admin/epay/channels/${id}`,
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  return requireServerSuccess(res.data).data ?? null
}

export async function replaceEpayChannel(
  id: number,
  input: EpayChannelReplaceInput,
  proofToken?: string
): Promise<EpayChannelReplaceResult> {
  const res = await api.post<ApiResponse<EpayChannelReplaceResult>>(
    `/api/adty/admin/epay/channels/${id}/replace`,
    input,
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  return requireServerSuccess(res.data).data
}

export async function revokeEpayChannel(id: number, proofToken?: string) {
  const res = await api.post<ApiResponse<null>>(
    `/api/adty/admin/epay/channels/${id}/revoke`,
    undefined,
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  requireServerSuccess(res.data)
}

export async function setEpayChannelStatus(
  id: number,
  status: EpayChannel['status'],
  proofToken?: string
) {
  const res = await api.post<ApiResponse<null>>(
    `/api/adty/admin/epay/channels/${id}/status`,
    { status },
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  requireServerSuccess(res.data)
}

export async function testEpayChannel(id: number): Promise<EpayTestResult[]> {
  const res = await api.post<ApiResponse<EpayTestResult[]>>(
    `/api/adty/admin/epay/channels/${id}/test`
  )
  return requireServerSuccess(res.data).data ?? []
}

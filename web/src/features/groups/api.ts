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
import { api, securityProofConfig, type ApiResponse } from '@/lib/api'
import type { GroupTexts } from '@/lib/group-display-types'
import { requireServerSuccess } from '@/lib/server-error-message'

export type { GroupTexts }

export type GroupRefs = {
  users: number
  tokens: number
  channels: number
  sites?: number
}

export type AdminGroup = {
  id: string
  names: GroupTexts
  descs: GroupTexts
  refs: GroupRefs
}

export const groupDisplayQueryKey = ['adty-groups', 'display'] as const
export const adminGroupsQueryKey = ['adty-groups', 'admin'] as const

export async function getAdminGroups(): Promise<AdminGroup[]> {
  const res = await api.get<ApiResponse<AdminGroup[]>>('/api/adty/admin/groups')
  return requireServerSuccess(res.data).data ?? []
}

export async function createAdminGroup(
  body: {
    name: string
    desc: string
  },
  proofToken?: string
): Promise<AdminGroup> {
  const res = await api.post<ApiResponse<AdminGroup>>(
    '/api/adty/admin/groups',
    body,
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  return requireServerSuccess(res.data).data
}

export async function updateAdminGroup(
  id: string,
  body: { names: GroupTexts; descs: GroupTexts },
  proofToken?: string
): Promise<AdminGroup> {
  const res = await api.put<ApiResponse<AdminGroup>>(
    `/api/adty/admin/groups/${encodeURIComponent(id)}`,
    body,
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  return requireServerSuccess(res.data).data
}

export async function migrateAdminGroup(
  id: string,
  to: string,
  proofToken?: string
): Promise<GroupRefs> {
  const res = await api.post<ApiResponse<GroupRefs>>(
    `/api/adty/admin/groups/${encodeURIComponent(id)}/migrate`,
    { to },
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  return requireServerSuccess(res.data).data
}

export async function deleteAdminGroup(
  id: string,
  proofToken?: string
): Promise<void> {
  const res = await api.delete<ApiResponse<null>>(
    `/api/adty/admin/groups/${encodeURIComponent(id)}`,
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  requireServerSuccess(res.data)
}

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
import { t } from 'i18next'

import { api, securityProofConfig, type ApiResponse } from '@/lib/api'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import type { TeamLedgerRow } from '../workspace/team-types'

export type { TeamLedgerRow }

/** Root sees every site; a site owner sees teams currently on its own site. */
export type TeamAdminScope = 'root' | 'owner'

export type TeamStatusFilter = '' | 'active' | 'closed'

export type TeamAdminRow = {
  id: number
  site_id: number
  source_site_id: number
  leader_user_id: number
  name: string
  discount: string
  status: string
  shared_quota: number
  created_at: number
  closed_at: number
  site_name: string
  source_site_name?: string
  leader_username: string
  active_members: number
  active_keys: number
}

export type TeamPricing = {
  team_id: number
  site_id: number
  site_status: string
  cost_factor: string
  pricing_groups: Array<{
    id: string
    names: Record<string, string>
    base_ratio: string
  }>
  default_pay_ratio: string
  group_pay_ratios: Record<string, string>
  version: number
}

export type TeamPricingPatch = {
  default_pay_ratio?: string
  group_pay_ratios: Record<string, string>
  expected_version: number
}

type TeamAdminMember = {
  user_id: number
  username: string
  role: string
  status: string
  independent_employee?: boolean
}

type TeamAdminKey = {
  token_id: number
  name: string
  user_id: number
  username?: string
  status: string
  binding_status?: string
}

export type TeamAdminDetail = TeamAdminRow & {
  members: TeamAdminMember[]
  keys: TeamAdminKey[]
  pricing: TeamPricing
}

type Page<T> = { items: T[]; total: number }

export const TEAM_ADMIN_PAGE_SIZE = 20

function teamsBase(scope: TeamAdminScope) {
  return scope === 'root' ? '/api/adty/admin/teams' : '/api/adty/site/teams'
}

export const teamAdminKeys = {
  all: ['adty-team-admin'] as const,
  lists: (scope: TeamAdminScope) => ['adty-team-admin', scope, 'list'] as const,
  list: (scope: TeamAdminScope, params: Record<string, unknown>) =>
    [...teamAdminKeys.lists(scope), params] as const,
  detail: (scope: TeamAdminScope, id: number) =>
    ['adty-team-admin', scope, 'detail', id] as const,
  ledger: (scope: TeamAdminScope, id: number, page: number) =>
    ['adty-team-admin', scope, 'ledger', id, page] as const,
}

export async function listAdminTeams(
  scope: TeamAdminScope,
  params: { p: number; status: TeamStatusFilter; q: string; siteId?: string }
): Promise<Page<TeamAdminRow>> {
  const query: Record<string, string | number> = {
    p: params.p,
    page_size: TEAM_ADMIN_PAGE_SIZE,
    q: params.q,
  }
  if (scope === 'owner') {
    // Without status the owner list returns active teams only.
    query.status = params.status === '' ? 'all' : params.status
  } else {
    if (params.status) query.status = params.status
    if (params.siteId !== undefined && params.siteId !== '') {
      query.site_id = params.siteId
    }
  }
  const res = await api.get<ApiResponse<Page<TeamAdminRow>>>(teamsBase(scope), {
    params: query,
  })
  return requireServerSuccess(res.data).data
}

// An absent target catalog is a failed read, not a team with zero groups.
function requireTeamPricing(pricing: TeamPricing, teamId: number): TeamPricing {
  if (
    pricing?.team_id !== teamId ||
    !Array.isArray(pricing.pricing_groups) ||
    !pricing.group_pay_ratios ||
    !Number.isSafeInteger(pricing.version)
  ) {
    throw createServerError(null, t('Failed to load team pricing'))
  }
  return pricing
}

export async function getAdminTeam(
  scope: TeamAdminScope,
  id: number,
  signal?: AbortSignal
): Promise<TeamAdminDetail> {
  const res = await api.get<ApiResponse<TeamAdminDetail>>(
    `${teamsBase(scope)}/${id}`,
    { signal }
  )
  const team = requireServerSuccess(res.data).data
  const pricing = requireTeamPricing(team.pricing, id)
  if (team.id !== id || pricing.site_id !== team.site_id) {
    throw createServerError(null, t('Failed to load team pricing'))
  }
  return team
}

export async function listAdminTeamLedger(
  scope: TeamAdminScope,
  id: number,
  page: number
): Promise<Page<TeamLedgerRow>> {
  const res = await api.get<ApiResponse<Page<TeamLedgerRow>>>(
    `${teamsBase(scope)}/${id}/ledgers`,
    { params: { p: page, page_size: TEAM_ADMIN_PAGE_SIZE } }
  )
  return requireServerSuccess(res.data).data
}

/** Saves the default team ratio and optional billing-group overrides atomically. */
export async function saveTeamPricing(
  scope: TeamAdminScope,
  id: number,
  body: TeamPricingPatch,
  proofToken?: string
): Promise<TeamPricing> {
  const url = `${teamsBase(scope)}/${id}/pricing`
  const res = await api.put<ApiResponse<TeamPricing>>(
    url,
    {
      ...body,
      default_pay_ratio: body.default_pay_ratio?.trim(),
    },
    proofToken ? securityProofConfig(proofToken) : undefined
  )
  return requireTeamPricing(requireServerSuccess(res.data).data, id)
}

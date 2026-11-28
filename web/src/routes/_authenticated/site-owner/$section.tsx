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
import { createFileRoute, redirect } from '@tanstack/react-router'

import { SiteOwnerCenter } from '@/features/adty-site-owner'
import {
  isSiteOwnerSection,
  SITE_OWNER_DEFAULT_SECTION,
} from '@/features/adty-site-owner/sections'
import { ROLE } from '@/lib/roles'
import { asEnumOrUndefined } from '@/lib/route-search'
import { useAuthStore } from '@/stores/auth-store'

const SITE_OWNER_BUSINESS_VALUES = ['owner_margin_topup'] as const

interface SiteOwnerSearch {
  trade_no?: string
  business?: (typeof SITE_OWNER_BUSINESS_VALUES)[number]
}

function validateSiteOwnerSearch(
  search: Record<string, unknown>
): SiteOwnerSearch {
  let tradeNo: string | undefined
  if (typeof search.trade_no === 'string') {
    const trimmed = search.trade_no.trim()
    if (trimmed.length >= 1 && trimmed.length <= 64) {
      tradeNo = trimmed
    }
  }
  return {
    trade_no: tradeNo,
    business: asEnumOrUndefined(search.business, SITE_OWNER_BUSINESS_VALUES),
  }
}

// The server checks ownership on every request; this only keeps non-owners
// from landing on an empty page.
export const Route = createFileRoute('/_authenticated/site-owner/$section')({
  validateSearch: validateSiteOwnerSearch,
  beforeLoad: ({ params, search }) => {
    if (!isSiteOwnerSection(params.section)) {
      throw redirect({
        to: '/site-owner/$section',
        params: { section: SITE_OWNER_DEFAULT_SECTION },
      })
    }
    const user = useAuthStore.getState().auth.user
    const isSuperAdmin = (user?.role ?? 0) >= ROLE.SUPER_ADMIN
    let allowed = Boolean(user?.adty_site_owner)
    if (params.section === 'history') {
      allowed = Boolean(user?.adty_archived_site_owner)
    } else if (params.section === 'manual') {
      allowed = Boolean(user?.adty_site_owner) || isSuperAdmin
    }
    if (!allowed) {
      throw redirect({ to: '/403' })
    }
    // Preserve payment return links targeting /site-owner/earnings for margin top-up.
    if (
      params.section === 'earnings' &&
      search.business === 'owner_margin_topup' &&
      search.trade_no
    ) {
      throw redirect({
        to: '/site-owner/$section',
        params: { section: 'wallets' },
        search: {
          trade_no: search.trade_no,
          business: search.business,
        },
        replace: true,
      })
    }
  },
  component: SiteOwnerPage,
})

function SiteOwnerPage() {
  const params = Route.useParams()
  const { trade_no, business } = Route.useSearch()
  return (
    <SiteOwnerCenter
      returnTradeNo={params.section === 'wallets' ? trade_no : undefined}
      returnBusiness={params.section === 'wallets' ? business : undefined}
      section={
        isSiteOwnerSection(params.section)
          ? params.section
          : SITE_OWNER_DEFAULT_SECTION
      }
    />
  )
}

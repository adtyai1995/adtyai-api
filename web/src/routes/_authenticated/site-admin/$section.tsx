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

import { SiteAdmin } from '@/features/reseller/admin'
import {
  canOpenSiteAdminSection,
  getFirstAccessibleSiteAdminSection,
  isSiteAdminSection,
  SITE_ADMIN_DEFAULT_SECTION,
  SITE_ADMIN_MOVED_SECTIONS,
  SITE_ADMIN_SECTIONS,
} from '@/features/reseller/admin/sections'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/_authenticated/site-admin/$section')({
  beforeLoad: ({ params, location }) => {
    const user = useAuthStore.getState().auth.user
    // Old ticket notification links and bookmarks keep their #case-N anchor.
    if (params.section === 'tickets' || params.section === 'teams') {
      throw redirect({
        to: SITE_ADMIN_MOVED_SECTIONS[params.section],
        hash: location.hash || undefined,
      })
    }
    if (!isSiteAdminSection(params.section)) {
      const fallback = getFirstAccessibleSiteAdminSection(user)
      if (!fallback) {
        throw redirect({ to: '/403' })
      }
      throw redirect({
        to: '/site-admin/$section',
        params: { section: fallback },
      })
    }
    const section = SITE_ADMIN_SECTIONS.find(
      (item) => item.id === params.section
    )
    if (!section || !canOpenSiteAdminSection(user, section)) {
      throw redirect({ to: '/403' })
    }
  },
  component: SiteAdminPage,
})

function SiteAdminPage() {
  const params = Route.useParams()
  return (
    <SiteAdmin
      section={
        isSiteAdminSection(params.section)
          ? params.section
          : SITE_ADMIN_DEFAULT_SECTION
      }
    />
  )
}

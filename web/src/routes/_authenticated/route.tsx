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

import { AuthenticatedLayout } from '@/components/layout'
import { loadConsoleLanguagePack } from '@/i18n/config'
import { resolveAuthentication } from '@/lib/auth-session'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

function isAllowedPureSiteOwnerPath(pathname: string): boolean {
  return (
    pathname === '/site-owner' ||
    pathname.startsWith('/site-owner/') ||
    pathname === '/security' ||
    pathname.startsWith('/security/') ||
    pathname.startsWith('/errors/')
  )
}

export const Route = createFileRoute('/_authenticated')({
  beforeLoad: async ({ location }) => {
    // The root guard may have skipped its refresh because no session hint was
    // present. That skip is an optimization for public pages and must not
    // decide a protected route, so resolve against the server before
    // redirecting. An in-memory session returns without a request.
    await Promise.all([
      resolveAuthentication(),
      loadConsoleLanguagePack().catch(() => undefined),
    ])

    const { auth } = useAuthStore.getState()

    if (!auth.user || !auth.accessToken) {
      throw redirect({
        to: '/sign-in',
        search: { redirect: location.href },
      })
    }
    if (
      (auth.user.staff_site_id ?? 0) > 0 &&
      location.pathname !== '/site-staff'
    ) {
      throw redirect({ to: '/site-staff' })
    }
    // R-32 #25: Site owners (non-admin) are restricted to pure management routes.
    if (
      auth.user.adty_site_owner === true &&
      auth.user.role < ROLE.ADMIN &&
      !isAllowedPureSiteOwnerPath(location.pathname)
    ) {
      throw redirect({
        to: '/site-owner/$section',
        params: { section: 'overview' },
      })
    }
  },
  component: AuthenticatedLayout,
})

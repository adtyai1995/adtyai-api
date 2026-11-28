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

import { FundReviewPanel } from '@/features/reseller/admin/components/site-fund-panel'
import { RootTeamAdmin } from '@/features/teams/admin'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

function AdminTeamsRoutePage() {
  return <RootTeamAdmin fundReviewContent={<FundReviewPanel siteId={0} />} />
}

// Cross-site global team administration is Root-only; site owners manage their own subsite teams under /site-owner/teams.
export const Route = createFileRoute('/_authenticated/admin-teams/')({
  beforeLoad: () => {
    if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
      throw redirect({ to: '/403' })
    }
  },
  component: AdminTeamsRoutePage,
})

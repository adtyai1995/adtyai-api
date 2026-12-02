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
import {
  createFileRoute,
  redirect,
  useRouterState,
} from '@tanstack/react-router'

import { AdminReferral } from '@/features/referral/admin'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/_authenticated/admin-referral/')({
  validateSearch: (
    search
  ): { withdrawals?: 'pending' | 'approved' | 'actionable' } => {
    const status = search.withdrawals
    if (
      status === 'pending' ||
      status === 'approved' ||
      status === 'actionable'
    ) {
      return { withdrawals: status }
    }
    return {}
  },
  beforeLoad: () => {
    const { auth } = useAuthStore.getState()
    if (
      !canAdmin(auth.user, ADTY_PERMISSIONS.REFERRAL_READ) &&
      !canAdmin(auth.user, ADTY_PERMISSIONS.REFERRAL_SETTINGS_READ)
    ) {
      throw redirect({ to: '/403' })
    }
  },
  component: ReferralPage,
})

function ReferralPage() {
  const { withdrawals } = Route.useSearch()
  const entry = useRouterState({
    select: (state) => state.location.state.__TSR_key,
  })
  return <AdminReferral key={entry} initialStatus={withdrawals} />
}

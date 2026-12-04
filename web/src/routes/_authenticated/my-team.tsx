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
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { TeamCommissionHistory } from '@/features/referral/components/team-commission-history'
import { refreshReferralEligibility } from '@/features/referral/lib/eligibility'
import { TeamPanel } from '@/features/teams/workspace/team-panel'
import { asOptionalString } from '@/lib/route-search'
import { hasTeamCommissionHistory, useAuthStore } from '@/stores/auth-store'

interface MyTeamSearch {
  trade_no?: string
}

export const Route = createFileRoute('/_authenticated/my-team')({
  validateSearch: (search: Record<string, unknown>): MyTeamSearch => ({
    trade_no: asOptionalString(search.trade_no),
  }),
  beforeLoad: async ({ context }) => {
    const user = await refreshReferralEligibility(context.queryClient)
    if (user?.adty_has_team !== true && !hasTeamCommissionHistory(user)) {
      throw redirect({
        to: '/dashboard/$section',
        params: { section: 'overview' },
        replace: true,
      })
    }
  },
  component: MyTeam,
})

function MyTeam() {
  const { t } = useTranslation()
  const { trade_no } = Route.useSearch()
  const navigate = Route.useNavigate()
  const user = useAuthStore((state) => state.auth.user)
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('My team')}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        {user?.adty_has_team && (
          <TeamPanel
            returnTradeNo={trade_no}
            onReturnClosed={() => {
              void navigate({
                search: (prev) => ({ ...prev, trade_no: undefined }),
                replace: true,
              })
            }}
          />
        )}
        {hasTeamCommissionHistory(user) && <TeamCommissionHistory />}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

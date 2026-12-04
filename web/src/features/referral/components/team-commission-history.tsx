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
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useAuthStore } from '@/stores/auth-store'

import { getHistoricalReferralProfile, referralQueryKeys } from '../api'
import { SiteCommissionPanel } from '../member/site-commission-panel'
import { ReferralStats } from './referral-stats'
import { CommissionTable, WithdrawalTable } from './referral-tables'
import { WithdrawDrawer } from './withdraw-drawer'

export function TeamCommissionHistory() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const user = useAuthStore((state) => state.auth.user)
  const [withdrawing, setWithdrawing] = useState(false)
  const profile = useAuthQuery({
    queryKey: [...referralQueryKeys.all, 'history', 'profile'],
    queryFn: getHistoricalReferralProfile,
    structuralSharing: false,
    enabled: user?.adty_has_legacy_main_commissions === true,
  })
  const refresh = () => {
    void client.invalidateQueries({ queryKey: referralQueryKeys.all })
    void client.invalidateQueries({ queryKey: ['adty-topup', 'balance'] })
  }
  return (
    <ContentSection title={t('Historical commissions')}>
      {user?.adty_has_legacy_main_commissions && (
        <>
          {profile.isLoading && <LoadingState />}
          {profile.isError && (
            <ErrorState onRetry={() => void profile.refetch()} />
          )}
          {profile.data && (
            <>
              <ReferralStats
                historical
                profile={profile.data}
                onWithdraw={() => setWithdrawing(true)}
              />
              <CommissionTable />
              <WithdrawalTable
                cancelWindowMinutes={profile.data.cancel_window_minutes}
              />
              <WithdrawDrawer
                open={withdrawing}
                onOpenChange={setWithdrawing}
                profile={profile.data}
                onDone={refresh}
                onRefreshProfile={() => void profile.refetch()}
              />
            </>
          )}
        </>
      )}
      {user?.adty_has_legacy_site_commissions && (
        <SiteCommissionPanel legacyMode onConverted={refresh} />
      )}
    </ContentSection>
  )
}

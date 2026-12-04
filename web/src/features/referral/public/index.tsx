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
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { publicReferralSettingsQueryOptions } from '@/features/referral/api'
import { ROLE } from '@/lib/roles'
import { excludesPersonalReferrals, useAuthStore } from '@/stores/auth-store'

import { AffiliateDetails } from './components/affiliate-details'

/** Public affiliate program page (adty task 8.6). Numbers come from the referral settings. */
export function AffiliateProgram() {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const signedIn = Boolean(user)
  const isAdmin = Boolean(user && user.role >= ROLE.ADMIN)
  const isSiteOwner =
    user?.adty_site_owner === true || user?.adty_archived_site_owner === true
  const isStaff = (user?.staff_site_id ?? 0) > 0
  const isTeamEmployee = excludesPersonalReferrals(user)
  const settings = useQuery(publicReferralSettingsQueryOptions())
  const data = settings.data
  // A program without a rate pays nothing yet, so it is shown as not open (adty convention I).
  const rate = data?.enabled ? data.default_rate : null
  const open = data !== undefined && rate !== null
  const freezeDays = Math.max(data?.freeze_days ?? 0, 0)

  let cta = null
  if (!signedIn) {
    cta = (
      <Button size='lg' render={<Link to='/sign-up' />}>
        {t('Sign up to start earning')}
      </Button>
    )
  } else if (!isAdmin && !isSiteOwner && !isStaff && !isTeamEmployee) {
    cta = (
      <Button size='lg' render={<Link to='/referral' />}>
        {t('Get my referral link')}
      </Button>
    )
  }

  return (
    <PublicLayout>
      <div className='mx-auto max-w-5xl space-y-14 py-10'>
        <section className='space-y-5 text-center'>
          <h1 className='text-4xl font-semibold tracking-tight'>
            {t('Affiliate Program')}
          </h1>
          {settings.isPending && (
            <Skeleton className='mx-auto h-6 w-72' aria-hidden />
          )}
          {settings.isError && (
            <ErrorState onRetry={() => void settings.refetch()} />
          )}
          {!settings.isPending && !settings.isError && open && (
            <p className='text-muted-foreground mx-auto max-w-2xl text-lg'>
              {freezeDays > 0
                ? t(
                    'Earn {{rate}}% of the paid consumption made by the people you invite, settled hourly and frozen for {{days}} days before auto-releasing.',
                    { rate, days: freezeDays }
                  )
                : t(
                    'Earn {{rate}}% of the paid consumption made by the people you invite, settled hourly with no freeze.',
                    { rate }
                  )}
            </p>
          )}
          {!settings.isPending && !settings.isError && !open && (
            <p className='text-muted-foreground mx-auto max-w-2xl text-lg'>
              {t('The affiliate program is not open yet. Check back soon.')}
            </p>
          )}
          {!settings.isError && open && cta && (
            <div className='flex justify-center'>{cta}</div>
          )}
        </section>

        {!settings.isError && data !== undefined && rate !== null && (
          <AffiliateDetails settings={{ ...data, default_rate: rate }} />
        )}
      </div>
    </PublicLayout>
  )
}

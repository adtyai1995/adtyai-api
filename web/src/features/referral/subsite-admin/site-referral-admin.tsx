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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { referralQueryKeys } from '@/features/referral/api'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { toIntlLocale } from '@/i18n/languages'
import { siteOwnerKeys } from '@/lib/adty-query-keys'
import { adtySiteQueryKey } from '@/lib/adty-site'
import { getSelf } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsd } from '@/lib/money-bigint'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { cn } from '@/lib/utils'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

import { CommissionWithdrawalPanel } from '../shared/commission-withdrawal-panel'
import {
  getOwnerSiteReferral,
  getOwnerSiteReferralOverview,
  resumeOwnerSiteCoverage,
  type SiteReferralOverview,
} from './api'
import { SiteAffiliatesTab } from './site-referral-affiliates-tab'
import { SiteAuditLogTab } from './site-referral-audit-tab'
import { SiteCommissionsTab } from './site-referral-commissions-tab'
import type { SubsiteAffiliateFilter } from './site-referral-helpers'
import { SiteReferralPanel } from './site-referral-panel'

function SiteReferralKpiStrip(props: { data: SiteReferralOverview }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n?.resolvedLanguage || i18n?.language)
  const data = props.data
  const riskHeldCount = (
    data as SiteReferralOverview & { risk_held_count?: number }
  )?.risk_held_count

  const items: Array<{ label: string; value: string; highlight?: boolean }> = [
    {
      label: t('Affiliates'),
      value: formatNumber(data.affiliates ?? 0, locale),
    },
    {
      label: t('Referred users'),
      value: formatNumber(data.bindings ?? 0, locale),
    },
    {
      label: t('Settling'),
      value: formatUsd(Number(data.pending ?? 0), locale, 8),
    },
    {
      label: t('Withdrawable'),
      value: formatUsd(Number(data.available ?? 0), locale, 8),
    },
    {
      label: t('Withdrawing'),
      value: formatUsd(Number(data.frozen ?? 0), locale, 8),
    },
    {
      label: t('Withdrawn'),
      value: formatUsd(Number(data.withdrawn ?? 0), locale, 8),
    },
  ]

  if (typeof riskHeldCount === 'number') {
    items.push({
      label: t('Risk held'),
      value: formatNumber(riskHeldCount, locale),
      highlight: riskHeldCount > 0,
    })
  }

  return (
    <div
      className={cn(
        'border-border bg-border grid grid-cols-2 gap-px overflow-hidden rounded-[14px] border',
        items.length >= 7
          ? 'lg:grid-cols-4 xl:grid-cols-7'
          : 'lg:grid-cols-3 xl:grid-cols-6'
      )}
    >
      {items.map((item) => (
        <div key={item.label} className='bg-card flex flex-col gap-1 px-5 py-4'>
          <span className='text-dim text-[12px] leading-none'>
            {item.label}
          </span>
          <span
            className={cn(
              'font-display text-[22px] leading-tight font-extrabold tracking-[-0.02em] tabular-nums',
              item.highlight && 'text-destructive'
            )}
          >
            {item.value}
          </span>
        </div>
      ))}
    </div>
  )
}

/** Unified subsite Promotion Management workspace matching main-site /admin-referral (R-34 #1, R-37 #1). */
export function SiteReferralAdmin(props: {
  siteId?: number
  closing?: boolean
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const closing = Boolean(props.closing)
  const [activeTab, setActiveTab] = useState('withdrawals')
  const [commissionAffiliateFilter, setCommissionAffiliateFilter] =
    useState<SubsiteAffiliateFilter | null>(null)

  const overview = useAuthQuery({
    queryKey: siteOwnerKeys.list('site-referral-overview', {}),
    queryFn: getOwnerSiteReferralOverview,
  })

  // Refresh /api/status and user self cache immediately when the subsite referral
  // enabled switch changes in SiteReferralPanel (R-35 #15).
  const referralRules = useAuthQuery({
    queryKey: siteOwnerKeys.list('site-referral', {}),
    queryFn: getOwnerSiteReferral,
  })
  const previousEnabledRef = useRef<boolean | undefined>(undefined)
  useEffect(() => {
    const currentEnabled = referralRules.data?.enabled
    if (currentEnabled === undefined) return
    if (
      previousEnabledRef.current !== undefined &&
      previousEnabledRef.current !== currentEnabled
    ) {
      void queryClient.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
      void queryClient.invalidateQueries({ queryKey: adtySiteQueryKey })
      void queryClient.invalidateQueries({ queryKey: referralQueryKeys.all })
      void queryClient.invalidateQueries({ queryKey: ['user', 'self'] })
      void getSelf()
        .then((res) => {
          if (res?.success && res.data) {
            useAuthStore.getState().auth.setUser(res.data as AuthUser)
          }
        })
        .catch(() => {})
    }
    previousEnabledRef.current = currentEnabled
  }, [referralRules.data?.enabled, queryClient])

  const resumeCoverage = useMutation({
    mutationFn: async () => {
      const proof = await verification.requestVerification({
        scope: 'site.owner.manage',
        context: { action: 'referral.config', target: props.siteId ?? 0 },
        title: t('Confirm it is you'),
        description: t(
          'Funding historical pending commissions requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await resumeOwnerSiteCoverage(proof.proof_token)
      return true
    },
    onSuccess: (submitted) => {
      if (!submitted) return
      toast.success(t('Historical commission coverage checked'))
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
      void invalidateSidebarBadges(queryClient)
    },
    onError: (error) => handleServerError(error),
  })

  const data = overview.data
  const pendingWithdrawals = data?.pending_withdrawals ?? 0
  const pendingCoverageCount = data?.pending_coverage_count ?? 0

  return (
    <div className='flex flex-col gap-4'>
      {overview.isError && (
        <ErrorState onRetry={() => void overview.refetch()} />
      )}
      {overview.isPending && <LoadingState />}
      {data && <SiteReferralKpiStrip data={data} />}

      <Tabs value={activeTab} onValueChange={setActiveTab}>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <TabsList
            variant='line'
            className='border-border h-auto flex-wrap justify-start gap-x-6 gap-y-1 rounded-none border-b p-0 [--tab-underline:var(--brand)] group-data-horizontal/tabs:h-auto'
          >
            <TabsTrigger
              value='withdrawals'
              className='text-dim hover:text-foreground data-active:text-foreground h-auto flex-none px-0 pt-0 pb-2.5 text-[13.5px] font-medium'
            >
              {t('Withdrawals')}
              {pendingWithdrawals > 0 && ` (${pendingWithdrawals})`}
            </TabsTrigger>
            <TabsTrigger
              value='affiliates'
              className='text-dim hover:text-foreground data-active:text-foreground h-auto flex-none px-0 pt-0 pb-2.5 text-[13.5px] font-medium'
            >
              {t('Affiliates')}
            </TabsTrigger>
            <TabsTrigger
              value='commissions'
              className='text-dim hover:text-foreground data-active:text-foreground h-auto flex-none px-0 pt-0 pb-2.5 text-[13.5px] font-medium'
            >
              {t('Commission details')}
            </TabsTrigger>
            <TabsTrigger
              value='audit-logs'
              className='text-dim hover:text-foreground data-active:text-foreground h-auto flex-none px-0 pt-0 pb-2.5 text-[13.5px] font-medium'
            >
              {t('Admin activity')}
            </TabsTrigger>
            <TabsTrigger
              value='settings'
              className='text-dim hover:text-foreground data-active:text-foreground h-auto flex-none px-0 pt-0 pb-2.5 text-[13.5px] font-medium'
            >
              {t('Settings')}
            </TabsTrigger>
          </TabsList>
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={resumeCoverage.isPending}
            onClick={() => resumeCoverage.mutate()}
          >
            {t('Cover historical commissions')}
            {pendingCoverageCount > 0 && ` (${pendingCoverageCount})`}
          </Button>
        </div>

        <TabsContent value='withdrawals' className='pt-3'>
          <CommissionWithdrawalPanel />
        </TabsContent>
        <TabsContent value='affiliates'>
          <SiteAffiliatesTab
            siteId={props.siteId}
            closing={closing}
            onViewCommissions={(row) => {
              setCommissionAffiliateFilter({
                userId: row.user_id,
                username: row.username,
              })
              setActiveTab('commissions')
            }}
          />
        </TabsContent>
        <TabsContent value='commissions'>
          <SiteCommissionsTab
            closing={closing}
            affiliateFilter={commissionAffiliateFilter}
            onClearAffiliateFilter={() => setCommissionAffiliateFilter(null)}
          />
        </TabsContent>
        <TabsContent value='audit-logs'>
          <SiteAuditLogTab />
        </TabsContent>
        <TabsContent value='settings' className='pt-4'>
          <SiteReferralPanel siteId={props.siteId} closing={closing} />
        </TabsContent>
      </Tabs>
      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}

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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { DraftNavigationProvider } from '@/components/settings/draft-navigation-provider'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { CommissionWithdrawalPanel } from '@/features/referral/shared/commission-withdrawal-panel'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { toIntlLocale } from '@/i18n/languages'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsd } from '@/lib/money-bigint'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  adminReferralKeys,
  getReferralBadges,
  getReferralOverview,
  runSettlement,
} from './api'
import { AffiliatePanel } from './components/affiliate-panel'
import {
  CommissionsPanel,
  type CommissionAffiliateFilter,
} from './components/commissions-panel'
import { AuditLogPanel } from './components/records-panels'
import { SettingsPanel } from './components/settings-panel'
import { WithdrawalPanel } from './components/withdrawal-panel'

type ReferralEntry = { initialStatus?: 'pending' | 'approved' | 'actionable' }

function WithdrawalWork(
  props: ReferralEntry & { canReview: boolean; canPayout: boolean }
) {
  const { canReview, canPayout } = props
  const [status, setStatus] = useState(() => {
    if (props.initialStatus === 'pending' && canReview) return 'pending'
    if (props.initialStatus === 'approved' && canPayout) return 'approved'
    if (canReview && canPayout) return 'actionable'
    if (canReview) return 'pending'
    if (canPayout) return 'approved'
    return ''
  })
  return (
    <div className='flex flex-col gap-8'>
      <WithdrawalPanel
        key={`platform-${status}`}
        {...props}
        status={status}
        onStatusChange={setStatus}
      />
      <CommissionWithdrawalPanel
        key={`closed-${status}`}
        closed
        status={status}
        canReview={canReview}
        canPay={canPayout}
      />
    </div>
  )
}

/** Referral admin (adty task 6.7): overview, pending reviews, affiliates, withdrawals, settings. */
export function AdminReferral(props: ReferralEntry = {}) {
  const initialStatus = props.initialStatus
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const user = useAuthStore((state) => state.auth.user)
  const canRead = canAdmin(user, ADTY_PERMISSIONS.REFERRAL_READ)
  const canReview = canAdmin(user, ADTY_PERMISSIONS.REFERRAL_REVIEW)
  const canPayout = canAdmin(user, ADTY_PERMISSIONS.REFERRAL_PAYOUT)
  const canAdjust = canAdmin(user, ADTY_PERMISSIONS.REFERRAL_ADJUST)
  const canSettings = canAdmin(user, ADTY_PERMISSIONS.REFERRAL_SETTINGS)
  const canReadSettings = canAdmin(
    user,
    ADTY_PERMISSIONS.REFERRAL_SETTINGS_READ
  )
  const [activeTab, setActiveTab] = useState(() =>
    canRead ? 'withdrawals' : 'settings'
  )
  const [commissionFilterAffiliate, setCommissionFilterAffiliate] =
    useState<CommissionAffiliateFilter | null>(null)
  const [settingsVisited, setSettingsVisited] = useState(() => !canRead)
  const effectiveTab = !canRead && canReadSettings ? 'settings' : activeTab
  const showSettingsPanel = settingsVisited || effectiveTab === 'settings'
  const overview = useAuthQuery({
    queryKey: adminReferralKeys.overview,
    queryFn: getReferralOverview,
    enabled: canRead,
  })
  const badges = useAuthQuery({
    queryKey: adminReferralKeys.badges,
    queryFn: getReferralBadges,
    enabled: canRead,
  })
  const { requestVerification, dialogProps: verificationDialogProps } =
    useSecureVerification()
  const settle = useMutation({
    mutationFn: runSettlement,
    onSuccess: () => {
      toast.success(t('Settlement finished'))
      void queryClient.invalidateQueries({ queryKey: adminReferralKeys.all })
      void invalidateSidebarBadges(queryClient)
    },
    onError: (err) => handleServerError(err),
  })
  const handleRunSettlement = async () => {
    const proof = await requestVerification(
      (user?.role ?? ROLE.GUEST) >= ROLE.SUPER_ADMIN
        ? {
            scope: 'adty.admin.site.lifecycle',
            context: { site_id: 0, action: 'hourly_settlement_run' },
            title: t('Verify to run settlement'),
            description: t(
              'Confirm your identity before manually running settlement.'
            ),
          }
        : {
            scope: 'adty.referral.admin.write',
            context: { action: 'settlements.run' },
            title: t('Verify to run settlement'),
            description: t(
              'Confirm your identity before manually running settlement.'
            ),
          }
    )
    if (!proof) return
    settle.mutate(proof.proof_token)
  }
  const data = overview.data
  const pendingWithdrawals =
    (badges.data?.pending_withdrawals ?? 0) +
    (badges.data?.approved_withdrawals ?? 0)

  return (
    <DraftNavigationProvider>
      <SectionPageLayout>
        <SectionPageLayout.Title>{t('Referral admin')}</SectionPageLayout.Title>
        <SectionPageLayout.Description>
          {t('Affiliates, commissions and withdrawal review.')}
        </SectionPageLayout.Description>
        <SectionPageLayout.Content>
          <div className='flex flex-col gap-6'>
            {canRead && overview.isError && (
              <ErrorState onRetry={() => void overview.refetch()} />
            )}
            {canRead && badges.isError && (
              <ErrorState onRetry={() => void badges.refetch()} />
            )}
            {canRead && overview.isPending && <LoadingState />}
            {canRead && data && (
              <div className='border-border bg-border grid grid-cols-2 gap-px overflow-hidden rounded-[14px] border lg:grid-cols-3 xl:grid-cols-6'>
                {[
                  {
                    label: t('Affiliates'),
                    value: formatNumber(data?.affiliates ?? 0, locale),
                  },
                  {
                    label: t('Referred users'),
                    value: formatNumber(data?.bindings ?? 0, locale),
                  },
                  {
                    label: t('Settling'),
                    value: formatUsd(Number(data?.pending ?? 0), locale, 6),
                  },
                  {
                    label: t('Withdrawable'),
                    value: formatUsd(Number(data?.available ?? 0), locale, 6),
                  },
                  {
                    label: t('Withdrawing'),
                    value: formatUsd(Number(data?.frozen ?? 0), locale, 6),
                  },
                  {
                    label: t('Withdrawn'),
                    value: formatUsd(Number(data?.withdrawn ?? 0), locale, 6),
                  },
                ].map((item) => (
                  <div
                    key={item.label}
                    className='bg-card flex flex-col gap-1 px-5 py-4'
                  >
                    <span className='text-dim text-[12px] leading-none'>
                      {item.label}
                    </span>
                    <span className='font-display text-[22px] leading-tight font-extrabold tracking-[-0.02em] tabular-nums'>
                      {item.value}
                    </span>
                  </div>
                ))}
              </div>
            )}
            <Tabs
              value={effectiveTab}
              onValueChange={(value) => {
                setActiveTab(value)
                if (value === 'settings') setSettingsVisited(true)
              }}
            >
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <TabsList
                  variant='line'
                  className='border-border h-auto flex-wrap justify-start gap-x-6 gap-y-1 rounded-none border-b p-0 [--tab-underline:var(--brand)] group-data-horizontal/tabs:h-auto'
                >
                  {canRead && (
                    <>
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
                    </>
                  )}
                  {canReadSettings && (
                    <TabsTrigger
                      value='settings'
                      className='text-dim hover:text-foreground data-active:text-foreground h-auto flex-none px-0 pt-0 pb-2.5 text-[13.5px] font-medium'
                    >
                      {t('Settings')}
                    </TabsTrigger>
                  )}
                </TabsList>
                {canAdjust && (
                  <Button
                    size='sm'
                    variant='outline'
                    disabled={settle.isPending}
                    onClick={() => void handleRunSettlement()}
                  >
                    {t('Run settlement now')}
                  </Button>
                )}
              </div>
              {canRead && (
                <>
                  <TabsContent value='withdrawals' className='pt-2'>
                    <WithdrawalWork
                      key={`${canReview}-${canPayout}-${initialStatus ?? ''}`}
                      initialStatus={initialStatus}
                      canReview={canReview}
                      canPayout={canPayout}
                    />
                  </TabsContent>
                  <TabsContent value='affiliates' className='pt-2'>
                    <AffiliatePanel
                      canAdjust={canAdjust}
                      onViewCommissions={(row) => {
                        setCommissionFilterAffiliate({
                          affiliateId: row.id,
                          userId: row.user_id,
                          username: row.username,
                        })
                        setActiveTab('commissions')
                      }}
                    />
                  </TabsContent>
                  <TabsContent value='commissions' className='pt-2'>
                    <CommissionsPanel
                      canAdjust={canAdjust}
                      affiliateFilter={commissionFilterAffiliate}
                      onClearAffiliateFilter={() =>
                        setCommissionFilterAffiliate(null)
                      }
                    />
                  </TabsContent>
                  <TabsContent value='audit-logs' className='pt-2'>
                    <AuditLogPanel />
                  </TabsContent>
                </>
              )}
              {canReadSettings && (
                <TabsContent value='settings' keepMounted className='pt-2'>
                  {showSettingsPanel && (
                    <SettingsPanel canWrite={canSettings} />
                  )}
                </TabsContent>
              )}
            </Tabs>
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <SecureVerificationDialog {...verificationDialogProps} />
    </DraftNavigationProvider>
  )
}

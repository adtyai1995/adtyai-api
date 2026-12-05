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
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { formatUsd } from '@/lib/money-bigint'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { availableWithdrawalTargets } from '../lib/labels'
import { useWithdrawalIntent } from '../shared/use-withdrawal-intent'
import type { ReferralProfile } from '../types'

type StatItem = {
  label: string
  value: string
  hint?: string
  negative?: boolean
}

function StatGrid(props: { items: StatItem[]; testId: string }) {
  // Connected cells share hairlines instead of floating as cards
  // (design system §4: 统计卡等分，1px 分界线相连).
  return (
    <div
      className={cn(
        'border-border bg-border grid grid-cols-2 gap-px overflow-hidden rounded-[14px] border',
        props.items.length === 5 ? 'lg:grid-cols-5' : 'lg:grid-cols-4'
      )}
      data-testid={props.testId}
    >
      {props.items.map((item) => (
        <div key={item.label} className='bg-card flex flex-col gap-1 px-5 py-4'>
          <span className='text-dim text-[12px] leading-none'>
            {item.label}
          </span>
          <span
            className={cn(
              'font-display text-[22px] leading-tight font-extrabold tracking-[-0.02em] tabular-nums',
              item.negative && 'text-destructive'
            )}
          >
            {item.value}
          </span>
          {item.hint && (
            <span className='text-muted-foreground text-[11px] leading-snug'>
              {item.hint}
            </span>
          )}
        </div>
      ))}
    </div>
  )
}

/** Funnel (clicks, sign-ups, paying, earned) and the commission account balances. */
export function ReferralStats(props: {
  profile: ReferralProfile
  historical?: boolean
  onWithdraw: () => void
}) {
  const { saved } = useWithdrawalIntent('/api/user/referral/withdrawals', 0)
  const allowBalance = useAuthStore(
    (state) => !state.auth.user?.is_team_employee
  )
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n?.resolvedLanguage || i18n?.language)
  const funnel = props.profile.funnel
  const account = props.profile.account
  const pendingHourRaw = Number(props.profile.pending_hour_usd ?? 0)
  const pendingHourUsd = Number.isFinite(pendingHourRaw) ? pendingHourRaw : 0
  const parsedWithdrawable =
    props.profile.withdrawable_amount !== undefined
      ? Number(props.profile.withdrawable_amount)
      : Number.NaN
  const withdrawableAmount = Number.isFinite(parsedWithdrawable)
    ? Math.max(0, parsedWithdrawable)
    : account.available_amount
  const parsedPendingNegative = Number(props.profile.pending_negative_usd ?? 0)
  const pendingNegativeUsd =
    Number.isFinite(parsedPendingNegative) && parsedPendingNegative > 0
      ? parsedPendingNegative
      : 0
  const canWithdraw =
    (props.historical || props.profile.enabled) &&
    props.profile.affiliate.status !== 'disabled' &&
    props.profile.affiliate.withdrawal_enabled &&
    availableWithdrawalTargets(props.profile, allowBalance).length > 0 &&
    withdrawableAmount > 0

  return (
    <div className='flex flex-col gap-4'>
      {!props.historical && (
        <StatGrid
          testId='referral-funnel'
          items={[
            { label: t('Clicks'), value: formatNumber(funnel.clicks, locale) },
            {
              label: t('Sign-ups'),
              value: formatNumber(funnel.signups, locale),
            },
            {
              label: t('Paying users'),
              value: formatNumber(funnel.paying, locale),
            },
            {
              label: t('Total commission'),
              value: formatUsd(Number(funnel.earned), locale, 6),
            },
          ]}
        />
      )}
      <div className='flex items-center justify-between'>
        <h2 className='text-[15px] font-semibold tracking-tight'>
          {t('Commission account')}
        </h2>
        <Button
          variant='brand'
          size='sm'
          disabled={!canWithdraw && !saved}
          onClick={props.onWithdraw}
        >
          {!canWithdraw && saved ? t('Check previous request') : t('Withdraw')}
        </Button>
      </div>
      <StatGrid
        testId='referral-account'
        items={[
          {
            label: t('Current hour estimate'),
            value: props.profile.pending_hour_needs_review
              ? t('Needs review')
              : formatUsd(pendingHourUsd, locale, 6),
            hint: props.profile.pending_hour_needs_review
              ? undefined
              : t('Settled hourly on the hour'),
          },
          {
            label: t('Pending / Held'),
            value: formatUsd(account.pending_amount, locale, 6),
          },
          {
            label: t('Withdrawable'),
            value: formatUsd(withdrawableAmount, locale, 6),
            negative: withdrawableAmount < 0,
            hint:
              pendingNegativeUsd > 0
                ? t('Pending negative offset: {{amount}} USD', {
                    amount:
                      props.profile.pending_negative_usd ??
                      String(pendingNegativeUsd),
                  })
                : undefined,
          },
          {
            label: t('Withdrawing'),
            value: formatUsd(account.frozen_amount, locale, 6),
          },
          {
            label: t('Withdrawn'),
            value: formatUsd(account.withdrawn_amount, locale, 6),
          },
        ]}
      />
    </div>
  )
}

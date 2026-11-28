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

import { officialCommissionStateLabel } from '@/features/referral/member/commission-states'
import { formatQuota } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'

import type {
  ManualRefundOccupancy,
  RefundPageFacts,
  TopupRefundResult,
} from '../api'
import { isPositiveAmount } from './order-action-helpers'

export interface RefundFactsSummaryProps {
  facts: RefundPageFacts
  occupancy: ManualRefundOccupancy | undefined
  fallbackUsername?: string
}

export function RefundFactsSummary(props: RefundFactsSummaryProps) {
  const { t } = useTranslation()
  const facts = props.facts
  const occupancy = props.occupancy

  return (
    <dl className='grid grid-cols-[minmax(0,1fr)_auto] gap-x-4 gap-y-1 text-sm'>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Site ID')}</dt>
        <dd className='text-right tabular-nums'>{facts.site_id}</dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('User')}</dt>
        <dd className='text-right tabular-nums'>
          {formatUserIdentity(
            facts.user_id,
            (facts as { username?: string }).username || props.fallbackUsername
          )}
        </dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Original principal')}</dt>
        <dd className='text-right tabular-nums'>{facts.face_usd} USD</dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Paid amount')}</dt>
        <dd className='text-right tabular-nums'>
          {facts.paid_amount} {facts.paid_currency}
        </dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Order rate')}</dt>
        <dd className='text-right tabular-nums'>{facts.order_rate}</dd>
      </div>
      {facts.team_principal_review_required && (
        <dd className='col-span-2 text-sm'>
          {t('This team recharge requires historical principal review')}
        </dd>
      )}
      {facts.principal_consumed_usd && (
        <div className='contents'>
          <dt className='text-muted-foreground'>{t('Consumed principal')}</dt>
          <dd className='text-right tabular-nums'>
            {facts.principal_consumed_usd} USD
          </dd>
        </div>
      )}
      {facts.principal_remaining_usd && (
        <div className='contents'>
          <dt className='text-muted-foreground'>{t('Remaining principal')}</dt>
          <dd className='text-right tabular-nums'>
            {facts.principal_remaining_usd} USD
          </dd>
        </div>
      )}
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('In-flight precharge')}</dt>
        <dd className='text-right tabular-nums'>
          {formatQuota(facts.pending_quota)}
        </dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Completed refund (S)')}</dt>
        <dd className='text-right tabular-nums'>
          {occupancy?.completed_usd ??
            facts.refund_completed_usd ??
            facts.cumulative_refund_usd}{' '}
          USD
        </dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('In-progress refund (H)')}</dt>
        <dd className='text-right tabular-nums'>
          {occupancy?.in_progress_usd ?? facts.refund_in_progress_usd ?? '0'}{' '}
          USD
        </dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Unknown payout (U)')}</dt>
        <dd className='text-right tabular-nums'>
          {occupancy?.unknown_usd ?? facts.refund_unknown_usd ?? '0'} USD
        </dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('External offset (X)')}</dt>
        <dd className='text-right tabular-nums'>
          {occupancy?.external_offset_usd ??
            facts.refund_external_offset_usd ??
            '0'}{' '}
          USD
        </dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Refund occupancy')}</dt>
        <dd className='text-right tabular-nums'>
          {formatQuota(occupancy?.occupied_quota ?? facts.refund_occupied_quota)}
        </dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Remaining refund cap')}</dt>
        <dd className='text-right tabular-nums'>
          {occupancy?.remaining_usd ?? facts.refund_remaining_usd ?? ''} USD
        </dd>
      </div>
      {(facts.manual_shortfall_usd || facts.manual_shortfall_quota) && (
        <div className='contents'>
          <dt className='text-muted-foreground'>
            {t('Manual-handling shortfall')}
          </dt>
          <dd className='text-right tabular-nums'>
            {facts.manual_shortfall_usd} USD
          </dd>
        </div>
      )}
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Bonus')}</dt>
        <dd className='text-right tabular-nums'>{facts.bonus_usd} USD</dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Bonus used')}</dt>
        <dd className='text-right tabular-nums'>
          {formatQuota(facts.bonus_used_quota)}
        </dd>
      </div>
      <div className='contents'>
        <dt className='text-muted-foreground'>{t('Bonus remaining')}</dt>
        <dd className='text-right tabular-nums'>
          {formatQuota(facts.bonus_remaining_quota)}
        </dd>
      </div>
      {facts.foreign_reference && (
        <div className='contents'>
          <dt className='text-muted-foreground'>{t('Foreign reference')}</dt>
          <dd className='text-right tabular-nums'>
            {facts.foreign_reference} {facts.paid_currency}
          </dd>
        </div>
      )}
    </dl>
  )
}

export function CommissionRefundPreviewDetails(props: {
  preview: TopupRefundResult
  siteId: number
}) {
  const { t } = useTranslation()
  const commission = props.preview.commission ?? props.preview.facts?.commission
  const issuedUsd = commission?.issued_usd || props.preview.commission_issued_usd
  const expectedClawbackUsd =
    commission?.expected_clawback_usd || props.preview.commission_clawback_usd
  const withdrawnUsd =
    commission?.withdrawn_usd || props.preview.commission_withdrawn_usd
  if (
    !commission &&
    !isPositiveAmount(issuedUsd) &&
    !isPositiveAmount(expectedClawbackUsd) &&
    !isPositiveAmount(withdrawnUsd)
  ) {
    return null
  }
  const isSubsiteOrder = props.siteId > 0
  const expected: [string, string][] = []
  if (commission) {
    if (
      commission.expected_release_usd !== undefined &&
      commission.expected_release_usd !== ''
    ) {
      expected.push([t('Expected release'), commission.expected_release_usd])
    }
    if (
      commission.expected_converted_clawback_usd !== undefined &&
      commission.expected_converted_clawback_usd !== ''
    ) {
      expected.push([
        t('Expected clawback from balance'),
        commission.expected_converted_clawback_usd,
      ])
    }
    if (
      commission.expected_withdrawn_recovery_usd !== undefined &&
      commission.expected_withdrawn_recovery_usd !== ''
    ) {
      expected.push([
        t('Expected recovery'),
        commission.expected_withdrawn_recovery_usd,
      ])
    }
    if (
      commission.expected_pending_coverage_cancel_usd !== undefined &&
      commission.expected_pending_coverage_cancel_usd !== '' &&
      (isSubsiteOrder ||
        isPositiveAmount(commission.expected_pending_coverage_cancel_usd))
    ) {
      expected.push([
        t('Expected pending-coverage reduction'),
        commission.expected_pending_coverage_cancel_usd,
      ])
    }
  }
  const hasDetailedExpected = expected.some(([, amount]) =>
    isPositiveAmount(amount)
  )
  const hasWithdrawnState = Boolean(
    commission?.states?.some(
      (item) =>
        item.state === 'withdrawn_released' && isPositiveAmount(item.amount_usd)
    )
  )
  return (
    <div className='space-y-1 text-sm'>
      {issuedUsd && (
        <p className='tabular-nums'>
          {t('Issued commission')}: {issuedUsd} USD
        </p>
      )}
      {commission?.states?.map((item) => (
        <p key={item.state} className='tabular-nums'>
          {t(officialCommissionStateLabel(item.state))}: {item.amount_usd} USD
        </p>
      ))}
      {expected.map(([label, amount]) => (
        <p key={label} className='tabular-nums'>
          {label}: {amount} USD
        </p>
      ))}
      {!hasDetailedExpected && isPositiveAmount(expectedClawbackUsd) && (
        <p className='tabular-nums'>
          {t('Commission clawback')}: {expectedClawbackUsd} USD
        </p>
      )}
      {!hasWithdrawnState && isPositiveAmount(withdrawnUsd) && (
        <p className='tabular-nums'>
          {t('Withdrawn commission')}: {withdrawnUsd} USD
        </p>
      )}
      {commission?.withdrawn_recovery_liable === 'inviter' &&
        isPositiveAmount(commission.expected_withdrawn_recovery_usd) && (
          <p>{t('Recovery liable party: inviter')}</p>
        )}
    </div>
  )
}

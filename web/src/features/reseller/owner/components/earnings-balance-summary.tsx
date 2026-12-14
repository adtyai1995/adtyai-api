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

import { toIntlLocale } from '@/i18n/languages'
import { formatTimestamp } from '@/lib/format'
import { formatUsd } from '@/lib/money-bigint'

import { isNegativeAmount } from '../lib/site-owner'
import type { OwnerEarnings } from '../types'
import { OwnerStatGrid, type OwnerStat } from './stat-grid'

export function EarningsBalanceSummary({
  balances,
  extraItems = [],
}: {
  balances: OwnerEarnings['balances']
  extraItems?: OwnerStat[]
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const money = (amount?: string) =>
    amount ? formatUsd(Number(amount), locale, 8) : '—'
  return (
    <div className='flex flex-col gap-2'>
      <OwnerStatGrid
        label={t('Earnings')}
        items={[
          {
            label: t('Pending settlement'),
            value: money(balances.pending_usd),
            negative: isNegativeAmount(balances.pending_usd),
          },
          {
            label: t('Settled, awaiting release'),
            value: balances.requires_review
              ? '—'
              : money(balances.maturing_usd),
          },
          {
            label: t('Available for operations'),
            value: balances.requires_review
              ? '—'
              : money(balances.operating_available_usd),
          },
          {
            label: t('Withdrawable'),
            value: balances.requires_review
              ? t(
                  'Contact the platform to reconcile this historical site account'
                )
              : money(balances.available_usd),
            negative: isNegativeAmount(balances.available_usd),
          },
          ...extraItems,
        ]}
      />
      <p className='text-muted-foreground text-xs'>
        {t(
          'Operating funds can include spread earnings still within the 24-hour withdrawal hold.'
        )}{' '}
        {t(
          'Site spread earnings become withdrawable 24 hours after each settlement.'
        )}
        {!balances.requires_review && balances.next_unlock_at > 0 && (
          <>
            {' '}
            {t('Next release: {{time}}', {
              time: formatTimestamp(balances.next_unlock_at),
            })}
          </>
        )}
      </p>
    </div>
  )
}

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

import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { Badge } from '@/components/ui/badge'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { toIntlLocale } from '@/i18n/languages'
import { formatUsd, isZeroAmount } from '@/lib/money-bigint'

import type { PartnerPublicTier } from './api'
import { formatCostFactor } from './partner-utils'

export function PartnerTiersCard({ tiers }: { tiers: PartnerPublicTier[] }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  if (tiers.length === 0) {
    return null
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className='text-lg'>{t('Site levels')}</CardTitle>
      </CardHeader>
      <CardContent>
        <StaticDataTable
          tableClassName='min-w-[520px]'
          tableProps={{
            'aria-label': t('Site levels'),
          }}
          data={tiers}
          getRowKey={(row) => row.code}
          columns={[
            {
              id: 'tier',
              header: t('Level'),
              cell: (row) => <span className='font-medium'>{row.name}</span>,
            },
            {
              id: 'threshold',
              header: t('Upgrade threshold'),
              cell: (row) => {
                const isStarter =
                  isZeroAmount(row.min_principal_usd) &&
                  isZeroAmount(row.deposit_usd)
                if (isStarter) {
                  return (
                    <Badge variant='secondary'>
                      {t('Default starter tier (instant on open)')}
                    </Badge>
                  )
                }
                if (isZeroAmount(row.min_principal_usd)) {
                  return (
                    <span className='text-muted-foreground text-xs'>
                      {t('No principal threshold')}
                    </span>
                  )
                }
                return (
                  <span className='tabular-nums'>
                    {formatUsd(Number(row.min_principal_usd), locale)}
                  </span>
                )
              },
            },
            {
              id: 'deposit',
              header: t('Margin requirement'),
              cellClassName: 'tabular-nums',
              cell: (row) => formatUsd(Number(row.deposit_usd), locale),
            },
            {
              id: 'cost-factor',
              header: t('Supply discount'),
              cellClassName: 'tabular-nums font-medium',
              cell: (row) => formatCostFactor(row.cost_factor),
            },
          ]}
        />
      </CardContent>
    </Card>
  )
}

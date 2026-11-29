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

import { StatusBadge } from '@/components/status-badge'

export function ReferralAffiliateStateBadges(props: {
  status?: string
  settlementEnabled: boolean
  withdrawalEnabled: boolean
  runsResellerSite?: boolean
  showNormalWhenClean?: boolean
}) {
  const { t } = useTranslation()
  const disabled = props.status === 'disabled'
  const settlementFrozen = !props.settlementEnabled
  const withdrawalFrozen = !props.withdrawalEnabled
  if (
    props.showNormalWhenClean &&
    !disabled &&
    !settlementFrozen &&
    !withdrawalFrozen &&
    !props.runsResellerSite
  ) {
    return (
      <StatusBadge label={t('Normal')} variant='success' copyable={false} />
    )
  }
  return (
    <div className='flex flex-wrap gap-1'>
      {disabled && (
        <StatusBadge label={t('Disabled')} variant='neutral' copyable={false} />
      )}
      {settlementFrozen && (
        <StatusBadge
          label={t('Settlement frozen')}
          variant='danger'
          copyable={false}
        />
      )}
      {withdrawalFrozen && (
        <StatusBadge
          label={t('Withdrawals frozen')}
          variant='danger'
          copyable={false}
        />
      )}
      {props.runsResellerSite && (
        <StatusBadge
          label={t('Runs a reseller site')}
          variant='info'
          copyable={false}
        />
      )}
    </div>
  )
}

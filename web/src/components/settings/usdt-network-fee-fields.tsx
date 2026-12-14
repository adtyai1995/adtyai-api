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

import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  USDT_NETWORKS,
  usdtNetworkLabel,
  type UsdtNetwork,
} from '@/lib/withdrawal-shared'

type Props = {
  idPrefix: string
  disabled: boolean
  networks: UsdtNetwork[]
  fees: Partial<Record<UsdtNetwork, string>>
  feeDecimalPlaces?: number
  invalidFees?: UsdtNetwork[]
  onToggleNetwork: (network: UsdtNetwork, checked: boolean) => void
  onFeeChange: (network: UsdtNetwork, value: string) => void
}

export function USDTNetworkFeeFields({
  idPrefix,
  disabled,
  networks,
  fees,
  feeDecimalPlaces = 8,
  invalidFees,
  onToggleNetwork,
  onFeeChange,
}: Props) {
  const { t } = useTranslation()
  return (
    <fieldset className='space-y-3' disabled={disabled}>
      <legend className='text-sm font-medium'>{t('Enabled chains')}</legend>
      <p className='text-muted-foreground text-sm'>
        {t('Leave the fee blank or enter 0 for a fee-free withdrawal.')}
      </p>
      {USDT_NETWORKS.map((network) => {
        const enabled = networks.includes(network)
        const id = `${idPrefix}-fee-${network}`
        return (
          <div key={network} className='flex flex-wrap items-center gap-4'>
            <label className='flex w-24 items-center gap-2 text-sm'>
              <Checkbox
                disabled={disabled}
                checked={enabled}
                onCheckedChange={(checked) =>
                  onToggleNetwork(network, checked === true)
                }
              />
              {usdtNetworkLabel(network)}
            </label>
            <Label className='sr-only' htmlFor={id}>
              {t('{{network}} withdrawal fee (USDT)', {
                network: usdtNetworkLabel(network),
              })}
            </Label>
            <Input
              id={id}
              className='w-36'
              type='number'
              inputMode='decimal'
              min='0'
              step={10 ** -feeDecimalPlaces}
              placeholder='0'
              disabled={disabled || !enabled}
              aria-invalid={invalidFees?.includes(network) || undefined}
              value={fees[network] ?? ''}
              onChange={(event) => onFeeChange(network, event.target.value)}
            />
            <span className='text-muted-foreground text-sm'>USDT</span>
          </div>
        )
      })}
    </fieldset>
  )
}

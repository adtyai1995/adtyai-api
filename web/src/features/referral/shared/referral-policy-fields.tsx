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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  CASH_WITHDRAW_METHODS,
  USDT_NETWORKS,
  usdtNetworkLabel,
  WITHDRAWAL_TARGET_LABELS,
  type CashWithdrawMethod,
  type UsdtNetwork,
} from '@/lib/withdrawal-shared'

type ReferralWithdrawMethodsFieldsProps = {
  idPrefix: string
  disabled: boolean
  methods: CashWithdrawMethod[]
  networks: UsdtNetwork[]
  usdtFee: string
  cnyRate: string
  usdtFeeLabel: string
  usdtChainError?: string
  feeMissingError?: string
  cnyRateMissingError?: string
  cnyRateHint?: ReactNode
  subsectionClassName?: string
  inputClassName?: string
  onToggleMethod: (method: CashWithdrawMethod, checked: boolean) => void
  onToggleNetwork: (network: UsdtNetwork, checked: boolean) => void
  onUsdtFeeChange: (value: string) => void
  onCnyRateChange: (value: string) => void
}

export function ReferralWithdrawMethodsFields({
  idPrefix,
  disabled,
  methods,
  networks,
  usdtFee,
  cnyRate,
  usdtFeeLabel,
  usdtChainError,
  feeMissingError,
  cnyRateMissingError,
  cnyRateHint,
  subsectionClassName = 'border-border space-y-4 border-t pt-4',
  inputClassName = 'w-44',
  onToggleMethod,
  onToggleNetwork,
  onUsdtFeeChange,
  onCnyRateChange,
}: ReferralWithdrawMethodsFieldsProps) {
  const { t } = useTranslation()
  const usdtEnabled = methods.includes('usdt')
  const alipayEnabled = methods.includes('alipay')

  return (
    <>
      <fieldset className='space-y-2'>
        <legend className='sr-only'>{t('Cash withdrawal methods')}</legend>
        <div className='flex flex-wrap gap-5'>
          {CASH_WITHDRAW_METHODS.map((method) => (
            <label
              key={method}
              className='flex items-center gap-2 text-sm font-medium'
            >
              <Checkbox
                disabled={disabled}
                checked={methods.includes(method)}
                onCheckedChange={(checked) =>
                  onToggleMethod(method, checked === true)
                }
              />
              {t(WITHDRAWAL_TARGET_LABELS[method])}
            </label>
          ))}
        </div>
      </fieldset>

      {usdtEnabled && (
        <div className={subsectionClassName}>
          <fieldset className='space-y-2'>
            <legend className='text-sm font-medium'>
              {t('Enabled chains')}
            </legend>
            <div className='flex flex-wrap gap-4'>
              {USDT_NETWORKS.map((network) => (
                <label
                  key={network}
                  className='flex items-center gap-2 text-sm'
                >
                  <Checkbox
                    disabled={disabled}
                    checked={networks.includes(network)}
                    onCheckedChange={(checked) =>
                      onToggleNetwork(network, checked === true)
                    }
                  />
                  {usdtNetworkLabel(network)}
                </label>
              ))}
            </div>
            {usdtChainError && (
              <p className='text-destructive text-xs'>{usdtChainError}</p>
            )}
          </fieldset>
          <div className='space-y-2'>
            <Label htmlFor={`${idPrefix}-usdt-fee`}>{usdtFeeLabel}</Label>
            <Input
              id={`${idPrefix}-usdt-fee`}
              className={inputClassName}
              disabled={disabled}
              type='number'
              min={0}
              step='0.000001'
              value={usdtFee}
              placeholder={t('Not set')}
              aria-invalid={Boolean(feeMissingError)}
              onChange={(event) => onUsdtFeeChange(event.target.value)}
            />
            {feeMissingError && (
              <p className='text-destructive text-xs'>{feeMissingError}</p>
            )}
          </div>
        </div>
      )}

      {alipayEnabled && (
        <div className={subsectionClassName}>
          <div className='space-y-2'>
            <Label htmlFor={`${idPrefix}-cny-rate`}>
              {t('CNY withdrawal rate (1 USD = ? CNY)')}
            </Label>
            <Input
              id={`${idPrefix}-cny-rate`}
              disabled={disabled}
              className={inputClassName}
              type='number'
              min={0}
              step='0.0001'
              value={cnyRate}
              placeholder={t('Not set')}
              aria-invalid={Boolean(cnyRateMissingError)}
              onChange={(event) => onCnyRateChange(event.target.value)}
            />
            {cnyRateMissingError ? (
              <p className='text-destructive text-xs'>{cnyRateMissingError}</p>
            ) : (
              cnyRateHint
            )}
          </div>
        </div>
      )}
    </>
  )
}

export type ReferralRuleFieldItem = {
  key: string
  label: string
  value: string
  min: number
  max?: number
  error?: string
  hint?: string
  placeholder?: string
}

export function ReferralRuleFieldsGrid(props: {
  idPrefix: string
  disabled: boolean
  items: ReferralRuleFieldItem[]
  inputClassName?: string
  onChange: (key: string, value: string) => void
}) {
  return (
    <>
      {props.items.map((item) => (
        <div key={item.key} className='space-y-2'>
          <Label htmlFor={`${props.idPrefix}-${item.key}`}>{item.label}</Label>
          <Input
            id={`${props.idPrefix}-${item.key}`}
            className={props.inputClassName}
            disabled={props.disabled}
            type='number'
            min={item.min}
            max={item.max}
            step={1}
            placeholder={item.placeholder}
            aria-invalid={Boolean(item.error)}
            value={item.value}
            onChange={(event) => props.onChange(item.key, event.target.value)}
          />
          {item.error ? (
            <p className='text-destructive text-xs'>{item.error}</p>
          ) : (
            item.hint && (
              <p className='text-muted-foreground text-xs'>{item.hint}</p>
            )
          )}
        </div>
      ))}
    </>
  )
}

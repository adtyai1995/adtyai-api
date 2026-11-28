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
import { AlertTriangle } from 'lucide-react'
import type { Control } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { InputGroup, InputGroupAddon } from '@/components/ui/input-group'
import type { PricingCurrency } from '@/features/model-pricing/currency'
import {
  hasValue,
  laneConfigs,
  type LaneKey,
  type ModelPricingFormValues,
  type PreviewRow,
  type PricingMode,
} from '@/features/model-pricing/model-pricing-core'
import { PricingAmountInput } from '@/features/model-pricing/pricing-amount-input'
import type { BillingUsageSchema } from '@/features/pricing/types'
import { cn } from '@/lib/utils'

import { PriceInput, PriceLane } from './model-pricing-inputs'

export function LegacyConversionNotice({
  pricingMode,
  wasConverted,
  isConverting,
  hasBillingExpr,
  conversionReason,
  onConvert,
}: {
  pricingMode: PricingMode
  wasConverted: boolean
  isConverting: boolean
  hasBillingExpr: boolean
  conversionReason: string
  onConvert: () => void
}) {
  const { t } = useTranslation()

  return (
    <>
      {pricingMode !== 'tiered_expr' && (
        <Alert className='border-amber-500/40 bg-warning/10 p-4 text-amber-900 dark:text-amber-100'>
          <AlertTriangle aria-hidden='true' className='size-5' />
          <AlertDescription className='space-y-3 text-sm text-inherit'>
            <p className='font-medium'>
              {t(
                'Legacy pricing is deprecated. Convert the current prices to an expression draft, then save to apply it.'
              )}
            </p>
            <Button
              type='button'
              className='w-full sm:w-auto'
              disabled={isConverting || hasBillingExpr}
              onClick={onConvert}
            >
              {isConverting
                ? t('Preparing conversion...')
                : t('Convert to expression')}
            </Button>
            {hasBillingExpr && (
              <p>
                {t(
                  'An expression draft already exists. Open the Expression tab to keep editing it.'
                )}
              </p>
            )}
            {conversionReason && <p role='status'>{t(conversionReason)}</p>}
          </AlertDescription>
        </Alert>
      )}
      {(pricingMode !== 'tiered_expr' || wasConverted) && (
        <p className='text-dim text-[12.5px]'>
          {t(
            'After conversion, expression reservation and rounding rules apply. Effective unit prices are preserved; individual rounded charges may differ.'
          )}
        </p>
      )}
    </>
  )
}

export function PerTokenPricingFields({
  embedded,
  currency,
  promptPriceId,
  promptPrice,
  lanePrices,
  laneEnabled,
  taskUsageSchema,
  onConfigureTaskPricing,
  onPromptPriceChange,
  onLaneToggle,
  onLanePriceChange,
}: {
  embedded: boolean
  currency: PricingCurrency
  promptPriceId: string
  promptPrice: string
  lanePrices: Record<LaneKey, string>
  laneEnabled: Record<LaneKey, boolean>
  taskUsageSchema?: BillingUsageSchema
  onConfigureTaskPricing: () => void
  onPromptPriceChange: (value: string) => void
  onLaneToggle: (lane: LaneKey, checked: boolean) => void
  onLanePriceChange: (lane: LaneKey, value: string) => void
}) {
  const { t } = useTranslation()

  return (
    <>
      {taskUsageSchema && Object.keys(taskUsageSchema).length > 0 && (
        <Alert className='mb-4'>
          <AlertDescription className='flex flex-col gap-3 text-xs'>
            <p>
              {t(
                'This is a task model billed by usage (e.g. seconds, resolution). Prices entered here act as a per-call base rate, not per-token prices.'
              )}
            </p>
            <p>
              {t(
                'Tip: after configuring one model, select others in the table and use bulk copy.'
              )}
            </p>
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='w-fit'
              onClick={onConfigureTaskPricing}
            >
              {t('Configure task pricing')}
            </Button>
          </AlertDescription>
        </Alert>
      )}
      <p className='text-muted-foreground mb-3 text-xs'>
        {embedded && (
          <>
            {t('{{currency}} price per 1M tokens.', {
              currency: currency.label,
            })}{' '}
          </>
        )}
        {t('Unset legacy prices use the billing engine defaults.')}
      </p>
      <div
        className={cn(
          'grid min-w-0 gap-3',
          embedded && '@min-[560px]/pricing-fields:grid-cols-2'
        )}
      >
        <Field className={cn('min-w-0', embedded && 'rounded-lg border p-3')}>
          <FieldLabel htmlFor={promptPriceId}>{t('Input price')}</FieldLabel>
          <FieldDescription
            id={`${promptPriceId}-description`}
            className={embedded ? 'text-xs' : undefined}
          >
            {t('{{currency}} price per 1M input tokens.', {
              currency: currency.label,
            })}
          </FieldDescription>
          <PriceInput
            currency={currency}
            id={promptPriceId}
            aria-describedby={`${promptPriceId}-description`}
            value={promptPrice}
            placeholder='3'
            onChange={onPromptPriceChange}
          />
        </Field>

        {laneConfigs.map((lane) => {
          const disabled =
            lane.key === 'audioOutput' &&
            (!laneEnabled.audioInput || !hasValue(lanePrices.audioInput))
          return (
            <PriceLane
              currency={currency}
              key={lane.key}
              compact={embedded}
              title={t(lane.titleKey)}
              description={t(lane.descriptionKey)}
              placeholder={lane.placeholder}
              value={lanePrices[lane.key]}
              enabled={laneEnabled[lane.key]}
              disabled={disabled}
              disabledReason={
                disabled
                  ? t('Audio output price requires an audio input price.')
                  : undefined
              }
              onEnabledChange={(checked) => onLaneToggle(lane.key, checked)}
              onChange={(value) => onLanePriceChange(lane.key, value)}
            />
          )
        })}
      </div>
    </>
  )
}

export function PerRequestPricingFields({
  control,
  currency,
}: {
  control: Control<ModelPricingFormValues>
  currency: PricingCurrency
}) {
  const { t } = useTranslation()

  return (
    <FieldGroup className='gap-5'>
      <FormField
        control={control}
        name='price'
        render={({ field }) => (
          <FormItem className='contents'>
            <Field>
              <FormLabel>{t('Fixed price')}</FormLabel>
              <InputGroup className='has-[[data-pricing-error]]:h-auto has-[[data-pricing-error]]:flex-wrap'>
                <InputGroupAddon>{currency.symbol}</InputGroupAddon>
                <FormControl>
                  <PricingAmountInput
                    {...field}
                    value={field.value ?? ''}
                    currency={currency}
                    grouped
                    placeholder='0.01'
                    onChange={field.onChange}
                  />
                </FormControl>
                <InputGroupAddon align='inline-end'>
                  {t('per request')}
                </InputGroupAddon>
              </InputGroup>
              <FormDescription>
                {t(
                  'Cost in {{currency}} per request, regardless of tokens used.',
                  { currency: currency.label }
                )}
              </FormDescription>
              <FormMessage />
            </Field>
          </FormItem>
        )}
      />
    </FieldGroup>
  )
}

export function ModelPricingPreviewAside({
  pricingMode,
  usesTaskPricing,
  hasPluginVariants,
  hasEffectivePreview,
  isPreviewError,
  previewRows,
}: {
  pricingMode: PricingMode
  usesTaskPricing: boolean
  hasPluginVariants: boolean
  hasEffectivePreview: boolean
  isPreviewError: boolean
  previewRows: PreviewRow[]
}) {
  const { t } = useTranslation()

  return (
    <aside
      aria-label={t('Preview')}
      className='bg-muted/20 min-w-0 rounded-lg border @min-[960px]/pricing-editor:sticky @min-[960px]/pricing-editor:top-0'
    >
      <div className='border-b px-3 py-2'>
        <div className='text-sm font-medium'>
          {!usesTaskPricing && hasPluginVariants ? (
            <>{t('Ordinary OpenAI')} · </>
          ) : null}
          {t('Preview')}
        </div>
      </div>
      <div className='divide-y'>
        {pricingMode === 'per-token' && !hasEffectivePreview && (
          <p className='text-muted-foreground px-3 py-2 text-xs' role='status'>
            {isPreviewError ? t('Failed to load model pricing') : t('Loading...')}
          </p>
        )}
        {(pricingMode !== 'per-token' || hasEffectivePreview) &&
          previewRows.map((row) => (
            <div key={row.key} className='grid gap-1 px-3 py-2.5'>
              <span className='text-muted-foreground text-xs'>{row.label}</span>
              <span
                className={cn(
                  'min-w-0 text-sm',
                  row.multiline
                    ? 'font-mono text-xs leading-5 break-words whitespace-pre-wrap'
                    : 'truncate'
                )}
              >
                {row.value}
              </span>
            </div>
          ))}
      </div>
    </aside>
  )
}

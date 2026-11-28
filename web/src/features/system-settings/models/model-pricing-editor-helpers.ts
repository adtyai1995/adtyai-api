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
import type { TFunction } from 'i18next'
import type { UseFormReturn } from 'react-hook-form'

import type { ModelPricingPluginVariant } from '@/features/model-pricing/api'
import {
  hasValue,
  laneConfigs,
  toNumberOrNull,
  type LaneKey,
  type ModelPricingFormValues,
  type ModelRatioData,
  type PricingMode,
} from '@/features/model-pricing/model-pricing-core'
import { pricingFromDraft } from '@/features/model-pricing/pricing'
import { formatPricingNumber } from '@/features/model-pricing/pricing-format'

export const DEFAULT_TOKEN_BILLING_EXPR = 'tier("base", p * 0 + c * 0)'

export const EMPTY_MODEL_PRICING_FORM_VALUES: ModelPricingFormValues = {
  name: '',
  price: '',
  ratio: '',
  cacheRatio: '',
  createCacheRatio: '',
  completionRatio: '',
  imageRatio: '',
  audioRatio: '',
  audioCompletionRatio: '',
}

export function resolveInitialPricingState(
  editData?: ModelRatioData | null
): {
  initialPricingMode: PricingMode
  initialBillingExpr: string
} {
  const hasLegacyPricing =
    Boolean(editData) &&
    [
      editData?.price,
      editData?.ratio,
      editData?.completionRatio,
      editData?.cacheRatio,
      editData?.createCacheRatio,
      editData?.imageRatio,
      editData?.audioRatio,
      editData?.audioCompletionRatio,
    ].some(hasValue)

  let initialPricingMode: PricingMode = 'tiered_expr'
  if (editData?.billingMode !== 'tiered_expr' && hasLegacyPricing) {
    initialPricingMode = hasValue(editData?.price) ? 'per-request' : 'per-token'
  }
  const initialBillingExpr =
    editData?.billingExpr ||
    (initialPricingMode === 'tiered_expr' ? DEFAULT_TOKEN_BILLING_EXPR : '')

  return { initialPricingMode, initialBillingExpr }
}

export function deriveLaneRatioValue(
  lane: LaneKey,
  price: string,
  promptPrice: string,
  lanePrices: Record<LaneKey, string>
): string {
  const priceNumber = toNumberOrNull(price)
  if (priceNumber === null) return ''

  if (lane === 'audioOutput') {
    const audioInputPrice = toNumberOrNull(lanePrices.audioInput)
    if (audioInputPrice === null || audioInputPrice === 0) return ''
    return formatPricingNumber(priceNumber / audioInputPrice)
  }

  const inputPrice = toNumberOrNull(promptPrice)
  if (inputPrice === null || inputPrice === 0) return ''
  return formatPricingNumber(priceNumber / inputPrice)
}

export function buildPreviewRequestJson(
  pricingMode: PricingMode,
  watchedValues: ModelPricingFormValues
): string {
  if (pricingMode !== 'per-token' || !watchedValues.name.trim()) {
    return ''
  }
  try {
    return JSON.stringify({
      model_name: watchedValues.name.trim(),
      pricing: pricingFromDraft({
        ...watchedValues,
        billingMode: 'per-token',
      }),
    })
  } catch {
    return ''
  }
}

export function collectModelPricingWarnings({
  editData,
  pricingMode,
  promptPrice,
  laneEnabled,
  lanePrices,
  t,
}: {
  editData?: ModelRatioData | null
  pricingMode: PricingMode
  promptPrice: string
  laneEnabled: Record<LaneKey, boolean>
  lanePrices: Record<LaneKey, string>
  t: TFunction
}): string[] {
  const nextWarnings: string[] = []
  const hasConflict =
    !!editData?.price &&
    [
      editData.ratio,
      editData.completionRatio,
      editData.cacheRatio,
      editData.createCacheRatio,
      editData.imageRatio,
      editData.audioRatio,
      editData.audioCompletionRatio,
    ].some(hasValue)

  if (hasConflict) {
    nextWarnings.push(
      t(
        'This model has both fixed-price and token-price settings. Saving the current mode will rewrite the conflicting fields.'
      )
    )
  }

  if (
    pricingMode === 'per-token' &&
    toNumberOrNull(promptPrice) === null &&
    laneConfigs.some(({ key }) => laneEnabled[key] && hasValue(lanePrices[key]))
  ) {
    nextWarnings.push(
      t('Input price is required before saving dependent prices.')
    )
  }

  if (
    pricingMode === 'per-token' &&
    laneEnabled.audioOutput &&
    !hasValue(lanePrices.audioInput)
  ) {
    nextWarnings.push(t('Audio output price requires an audio input price.'))
  }

  return nextWarnings
}

export function validateModelPricingForm({
  form,
  pricingMode,
  promptPrice,
  laneEnabled,
  lanePrices,
  t,
}: {
  form: UseFormReturn<ModelPricingFormValues>
  pricingMode: PricingMode
  promptPrice: string
  laneEnabled: Record<LaneKey, boolean>
  lanePrices: Record<LaneKey, string>
  t: TFunction
}): boolean {
  if (
    pricingMode === 'per-token' &&
    ((toNumberOrNull(promptPrice) === 0 &&
      laneConfigs.some(
        ({ key }) =>
          laneEnabled[key] && (toNumberOrNull(lanePrices[key]) ?? 0) > 0
      )) ||
      (toNumberOrNull(lanePrices.audioInput) === 0 &&
        laneEnabled.audioOutput &&
        (toNumberOrNull(lanePrices.audioOutput) ?? 0) > 0))
  ) {
    form.setError('ratio', {
      message: t(
        'Use expression pricing when a dependent price is non-zero and its base price is zero.'
      ),
    })
    return false
  }
  if (
    pricingMode === 'per-token' &&
    toNumberOrNull(promptPrice) === null &&
    laneConfigs.some(({ key }) => laneEnabled[key] && hasValue(lanePrices[key]))
  ) {
    form.setError('ratio', {
      message: t('Input price is required before saving dependent prices.'),
    })
    return false
  }

  if (
    pricingMode === 'per-token' &&
    laneEnabled.audioOutput &&
    !hasValue(lanePrices.audioInput)
  ) {
    form.setError('audioRatio', {
      message: t('Audio output price requires an audio input price.'),
    })
    return false
  }

  return true
}

export function buildModelPricingSubmitData({
  values,
  pricingMode,
  resolvedBillingExpr,
  requestRuleExpr,
  pluginExpressions,
  editData,
  pluginVariants,
}: {
  values: ModelPricingFormValues
  pricingMode: PricingMode
  resolvedBillingExpr: string
  requestRuleExpr: string
  pluginExpressions: Record<string, string>
  editData?: ModelRatioData | null
  pluginVariants?: ModelPricingPluginVariant[]
}): ModelRatioData {
  const data: ModelRatioData = {
    name: values.name.trim(),
    ...(editData?.pluginBillingExpr ||
    pluginVariants?.length ||
    Object.keys(pluginExpressions).length
      ? { pluginBillingExpr: pluginExpressions }
      : {}),
    billingMode: pricingMode,
    price: values.price || '',
    ratio: values.ratio || '',
    cacheRatio: values.cacheRatio || '',
    createCacheRatio: values.createCacheRatio || '',
    completionRatio: values.completionRatio || '',
    imageRatio: values.imageRatio || '',
    audioRatio: values.audioRatio || '',
    audioCompletionRatio: values.audioCompletionRatio || '',
  }

  if (pricingMode === 'tiered_expr') {
    data.billingExpr = resolvedBillingExpr
    data.requestRuleExpr = requestRuleExpr
  }

  return data
}

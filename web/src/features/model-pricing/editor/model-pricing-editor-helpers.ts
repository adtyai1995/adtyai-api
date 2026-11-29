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
import type { ModelPricingPluginVariant } from '@/features/model-pricing/api'
import type {
  ModelPricingFormValues,
  ModelRatioData,
} from '@/features/model-pricing/model-pricing-core'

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

export function resolveInitialBillingExpr(
  editData?: ModelRatioData | null
): string {
  return editData?.billingExpr || DEFAULT_TOKEN_BILLING_EXPR
}

export function buildModelPricingSubmitData({
  values,
  resolvedBillingExpr,
  requestRuleExpr,
  pluginExpressions,
  editData,
  pluginVariants,
}: {
  values: ModelPricingFormValues
  resolvedBillingExpr: string
  requestRuleExpr: string
  pluginExpressions: Record<string, string>
  editData?: ModelRatioData | null
  pluginVariants?: ModelPricingPluginVariant[]
}): ModelRatioData {
  return {
    name: values.name.trim(),
    ...(editData?.pluginBillingExpr ||
    pluginVariants?.length ||
    Object.keys(pluginExpressions).length
      ? { pluginBillingExpr: pluginExpressions }
      : {}),
    billingMode: 'tiered_expr',
    price: '',
    ratio: '',
    cacheRatio: '',
    createCacheRatio: '',
    completionRatio: '',
    imageRatio: '',
    audioRatio: '',
    audioCompletionRatio: '',
    billingExpr: resolvedBillingExpr,
    requestRuleExpr,
  }
}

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
import { Plus } from 'lucide-react'
import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  USD_PRICING_CURRENCY,
  type PricingCurrency,
} from '@/features/model-pricing/currency'
import {
  buildRequestRuleExpr,
  combineBillingExpr,
  createEmptyRuleGroup,
  splitBillingExprAndRequestRules,
  tryParseRequestRuleExpr,
  type RequestRuleGroup,
} from '@/features/pricing/lib/billing-expr'
import { compileBillingExpression } from '@/lib/billing-engine/parser'

import {
  LlmPromptHelper,
  PresetSection,
  RawExprEditor,
  type TieredPricingPreset,
} from './tiered-pricing-presets'
import { CostEstimator, RuleGroupCard } from './tiered-pricing-rules'

export type TieredPricingEditorProps = {
  currency?: PricingCurrency
  modelName?: string
  billingExpr: string
  requestRuleExpr: string
  onBillingExprChange: (next: string) => void
  onRequestRuleExprChange: (next: string) => void
  onRequestRuleDraftInvalidChange: (invalid: boolean) => void
}

type RequestRuleDraft = RequestRuleGroup & { id: number }

function createRuleDrafts(groups: RequestRuleGroup[]): RequestRuleDraft[] {
  return groups.map((group, id) => ({ ...group, id }))
}

function readRuleDrafts(expression: string): RequestRuleDraft[] {
  const groups = tryParseRequestRuleExpr(expression)
  if (!groups || buildRequestRuleExpr(groups) === null) return []
  return createRuleDrafts(groups)
}

export const TieredPricingEditor = memo(function TieredPricingEditor({
  currency = USD_PRICING_CURRENCY,
  modelName,
  billingExpr: currentExpr,
  requestRuleExpr: currentRequestRuleExpr,
  onBillingExprChange,
  onRequestRuleExprChange,
  onRequestRuleDraftInvalidChange,
}: TieredPricingEditorProps) {
  const { t } = useTranslation()
  const [baseExpr, setBaseExpr] = useState(currentExpr)
  const [ruleExpr, setRuleExpr] = useState(currentRequestRuleExpr)
  const [rawExpr, setRawExpr] = useState(() =>
    combineBillingExpr(currentExpr, currentRequestRuleExpr)
  )
  const [requestRuleGroups, setRequestRuleGroups] = useState(() =>
    readRuleDrafts(currentRequestRuleExpr)
  )
  const [invalidRequestRuleDraft, setInvalidRequestRuleDraft] = useState(false)
  const loadedModel = useRef(modelName)

  useEffect(() => {
    if (loadedModel.current === modelName) return
    loadedModel.current = modelName
    setBaseExpr(currentExpr)
    setRuleExpr(currentRequestRuleExpr)
    setRawExpr(combineBillingExpr(currentExpr, currentRequestRuleExpr))
    setRequestRuleGroups(readRuleDrafts(currentRequestRuleExpr))
    setInvalidRequestRuleDraft(false)
  }, [modelName, currentExpr, currentRequestRuleExpr])

  useEffect(() => {
    onRequestRuleDraftInvalidChange(invalidRequestRuleDraft)
  }, [invalidRequestRuleDraft, onRequestRuleDraftInvalidChange])

  const compileError = useMemo(() => {
    const trimmed = rawExpr.trim()
    if (!trimmed) return null
    const result = compileBillingExpression(trimmed)
    return result.status === 'ready' ? null : result.diagnostic
  }, [rawExpr])

  const invalidDraft = Boolean(compileError) || invalidRequestRuleDraft
  const canUseVisualRules = !ruleExpr || requestRuleGroups.length > 0

  const handleRawChange = useCallback(
    (value: string) => {
      setRawExpr(value)
      const split = splitBillingExprAndRequestRules(value)
      setBaseExpr(split.billingExpr)
      setRuleExpr(split.requestRuleExpr)
      setRequestRuleGroups(readRuleDrafts(split.requestRuleExpr))
      setInvalidRequestRuleDraft(false)
      onBillingExprChange(split.billingExpr)
      onRequestRuleExprChange(split.requestRuleExpr)
    },
    [onBillingExprChange, onRequestRuleExprChange]
  )

  const applyPreset = useCallback(
    (preset: TieredPricingPreset) => {
      const groups = preset.requestRules || []
      const rules = buildRequestRuleExpr(groups)
      setRequestRuleGroups(createRuleDrafts(groups))
      setInvalidRequestRuleDraft(rules === null)
      if (rules === null) return
      const combined = combineBillingExpr(preset.expr, rules)
      setRawExpr(combined)
      setBaseExpr(preset.expr)
      setRuleExpr(rules)
      onBillingExprChange(preset.expr)
      onRequestRuleExprChange(rules)
    },
    [onBillingExprChange, onRequestRuleExprChange]
  )

  const handleRuleGroupsChange = useCallback(
    (next: RequestRuleDraft[]) => {
      setRequestRuleGroups(next)
      const rules = buildRequestRuleExpr(next)
      setInvalidRequestRuleDraft(rules === null)
      if (rules === null) return
      setRuleExpr(rules)
      setRawExpr(combineBillingExpr(baseExpr, rules))
      onRequestRuleExprChange(rules)
    },
    [baseExpr, onRequestRuleExprChange]
  )

  return (
    <div className='space-y-5' data-billing-invalid={invalidDraft || undefined}>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <p className='text-dim text-[12.5px]'>
          {t(
            'Raw expressions and presets use USD. Currency selection only converts visual price inputs and monetary previews.'
          )}
        </p>
        <LlmPromptHelper modelName={modelName} />
      </div>

      <PresetSection applyPreset={applyPreset} />

      <div className='bg-muted/30 space-y-3 rounded-md border p-3'>
        <RawExprEditor exprString={rawExpr} onChange={handleRawChange} />
        {compileError && (
          <p role='alert' className='text-destructive text-xs'>
            {compileError.detail || t('Invalid expression syntax')}
          </p>
        )}

        <div className='space-y-3 border-t pt-3'>
          <div className='space-y-1'>
            <h4 className='text-sm font-medium'>{t('Request rule pricing')}</h4>
            <p className='text-dim text-[12.5px]'>
              {t(
                'When conditions match, the final price is multiplied by X. Multiple matches multiply together; values < 1 act as discounts.'
              )}
            </p>
          </div>

          {invalidRequestRuleDraft && (
            <p role='alert' className='text-destructive text-xs'>
              {t(
                'Complete or remove invalid request rule conditions and enter a non-negative multiplier before saving.'
              )}
            </p>
          )}

          {!canUseVisualRules ? (
            <Alert>
              <AlertDescription className='text-xs'>
                {t(
                  'This expression is too complex for the visual editor. Please switch to expression mode to edit.'
                )}
              </AlertDescription>
            </Alert>
          ) : (
            <>
              {requestRuleGroups.map((group, groupIndex) => (
                <RuleGroupCard
                  key={group.id}
                  group={group}
                  index={groupIndex}
                  onChange={(next) => {
                    const updated = [...requestRuleGroups]
                    updated[groupIndex] = { ...next, id: group.id }
                    handleRuleGroupsChange(updated)
                  }}
                  onRemove={() =>
                    handleRuleGroupsChange(
                      requestRuleGroups.filter(({ id }) => id !== group.id)
                    )
                  }
                />
              ))}
              <Button
                type='button'
                variant='outline'
                size='sm'
                className='h-9 w-36 justify-center'
                onClick={() =>
                  handleRuleGroupsChange([
                    ...requestRuleGroups,
                    {
                      ...createEmptyRuleGroup(),
                      id: (requestRuleGroups.at(-1)?.id ?? -1) + 1,
                    },
                  ])
                }
              >
                <Plus className='mr-2 h-4 w-4' />
                {t('Add rule group')}
              </Button>
            </>
          )}
        </div>
      </div>

      <CostEstimator
        effectiveExpr={baseExpr}
        fullExpr={rawExpr}
        currency={currency}
      />
    </div>
  )
})

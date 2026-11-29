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
import { zodResolver } from '@hookform/resolvers/zod'
import { Save } from 'lucide-react'
import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import type { ModelPricingPluginVariant } from '@/features/model-pricing/api'
import {
  getSitePricingCurrency,
  isValidPricingCurrency,
  USD_PRICING_CURRENCY,
} from '@/features/model-pricing/currency'
import {
  EMPTY_LANE_ENABLED,
  EMPTY_LANE_PRICES,
  buildPreviewRows,
  createModelPricingSchema,
  usesTaskModelPricing,
  type ModelPricingFormValues,
  type ModelRatioData,
  type PreviewRow,
} from '@/features/model-pricing/model-pricing-core'
import { PricingCurrencySelector } from '@/features/model-pricing/pricing-currency-selector'
import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'
import { combineBillingExpr } from '@/features/pricing/lib/billing-expr'
import { pluginExpressionsEqual } from '@/features/pricing/lib/plugin-pricing'
import {
  createDefaultTaskVisualConfig,
  generateTaskExprFromConfig,
} from '@/features/pricing/lib/task-expr'
import type { BillingUsageSchema } from '@/features/pricing/types'
import { cn } from '@/lib/utils'
import { usePricingPreferencesStore } from '@/stores/pricing-preferences-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  buildModelPricingSubmitData,
  DEFAULT_TOKEN_BILLING_EXPR,
  EMPTY_MODEL_PRICING_FORM_VALUES,
  resolveInitialBillingExpr,
} from './model-pricing-editor-helpers'
import { TaskPluginPricingEditor } from './task-plugin-pricing-editor'
import { TaskUsagePricingEditor } from './task-usage-pricing-editor'
import { TieredPricingEditor } from './tiered-pricing-editor'

export type ModelPricingEditorPanelProps = {
  editData?: ModelRatioData | null
  onSave?: () => void | Promise<void>
  isSaving?: boolean
  usageSchema?: BillingUsageSchema
  pluginVariants?: ModelPricingPluginVariant[]
  onDirtyChange?: (dirty: boolean) => void
  scrollHeader?: ReactNode
  className?: string
  embedded?: boolean
}

export type ModelPricingEditorPanelHandle = {
  commitDraft: () => Promise<ModelRatioData | null>
}

function ModelPricingPreviewAside(props: {
  usesTaskPricing: boolean
  hasPluginVariants: boolean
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
          {!props.usesTaskPricing && props.hasPluginVariants ? (
            <>{t('Ordinary OpenAI')} · </>
          ) : null}
          {t('Preview')}
        </div>
      </div>
      <div className='divide-y'>
        {props.previewRows.map((row) => (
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

export const ModelPricingEditorPanel = forwardRef<
  ModelPricingEditorPanelHandle,
  ModelPricingEditorPanelProps
>(function ModelPricingEditorPanel(
  {
    editData,
    className,
    onSave,
    isSaving,
    usageSchema,
    pluginVariants,
    onDirtyChange,
    embedded = false,
    scrollHeader,
  },
  ref
) {
  const { t } = useTranslation()
  const formElementRef = useRef<HTMLFormElement>(null)
  const currencyConfig = useSystemConfigStore((state) => state.config.currency)
  const preference = usePricingPreferencesStore((state) => state.currency)
  const siteCurrency = useMemo(
    () => getSitePricingCurrency(currencyConfig),
    [currencyConfig]
  )
  const currency =
    preference === 'site' && isValidPricingCurrency(siteCurrency)
      ? siteCurrency
      : USD_PRICING_CURRENCY
  const initialBillingExpr = resolveInitialBillingExpr(editData)
  const [billingExpr, setBillingExpr] = useState(initialBillingExpr)
  const [requestRuleExpr, setRequestRuleExpr] = useState(
    editData?.requestRuleExpr || ''
  )
  const [pluginExpressions, setPluginExpressions] = useState<
    Record<string, string>
  >(editData?.pluginBillingExpr ?? {})
  const [editorReloadToken, setEditorReloadToken] = useState(0)
  const [ordinaryPricingModel, setOrdinaryPricingModel] = useState<
    string | null
  >(null)
  const isEditMode = Boolean(editData)
  const { models: pricingModels } = usePricingData()

  const form = useForm<ModelPricingFormValues>({
    resolver: zodResolver(createModelPricingSchema(t)),
    defaultValues: EMPTY_MODEL_PRICING_FORM_VALUES,
  })
  const watchedValues = useWatch({
    control: form.control,
  }) as ModelPricingFormValues

  const usageSchemaByModel = useMemo(
    () =>
      new Map(
        pricingModels.map((model) => [
          model.model_name,
          model.billing_usage_schema,
        ])
      ),
    [pricingModels]
  )
  const usageExamplesByModel = useMemo(
    () =>
      new Map(
        pricingModels.map((model) => [
          model.model_name,
          model.billing_usage_examples,
        ])
      ),
    [pricingModels]
  )
  const taskUsageSchema =
    usageSchema ??
    pluginVariants?.find((variant) => !variant.stale)?.usage_schema ??
    usageSchemaByModel.get(watchedValues.name.trim())
  const taskUsageExamples =
    usageExamplesByModel.get(watchedValues.name.trim()) ??
    pluginVariants?.find((variant) => !variant.stale)?.usage_examples
  const usesTaskPricing =
    ordinaryPricingModel !== watchedValues.name &&
    usesTaskModelPricing(editData, taskUsageSchema, pluginVariants)
  const defaultTaskBillingExpr = useMemo(
    () =>
      taskUsageSchema
        ? generateTaskExprFromConfig(
            createDefaultTaskVisualConfig(taskUsageSchema),
            taskUsageSchema
          )
        : '',
    [taskUsageSchema]
  )
  const resolvedBillingExpr =
    usesTaskPricing &&
    taskUsageSchema &&
    (!billingExpr || billingExpr === DEFAULT_TOKEN_BILLING_EXPR)
      ? defaultTaskBillingExpr
      : billingExpr

  useEffect(() => {
    setPluginExpressions(editData?.pluginBillingExpr ?? {})
    setOrdinaryPricingModel(null)
    if (editData) {
      form.reset({
        ...EMPTY_MODEL_PRICING_FORM_VALUES,
        name: editData.name,
      })
      setBillingExpr(initialBillingExpr)
      setRequestRuleExpr(editData.requestRuleExpr || '')
    } else {
      form.reset(EMPTY_MODEL_PRICING_FORM_VALUES)
      setBillingExpr(DEFAULT_TOKEN_BILLING_EXPR)
      setRequestRuleExpr('')
    }
    setEditorReloadToken((token) => token + 1)
  }, [editData, form, initialBillingExpr])

  useEffect(() => {
    onDirtyChange?.(
      form.formState.isDirty ||
        billingExpr !== initialBillingExpr ||
        requestRuleExpr !== (editData?.requestRuleExpr ?? '') ||
        !pluginExpressionsEqual(pluginExpressions, editData?.pluginBillingExpr)
    )
  }, [
    onDirtyChange,
    form.formState.isDirty,
    billingExpr,
    requestRuleExpr,
    editData,
    initialBillingExpr,
    pluginExpressions,
  ])

  const previewRows = useMemo(
    () =>
      buildPreviewRows(
        watchedValues,
        'tiered_expr',
        resolvedBillingExpr,
        requestRuleExpr,
        '',
        EMPTY_LANE_PRICES,
        EMPTY_LANE_ENABLED,
        t,
        currency
      ),
    [resolvedBillingExpr, requestRuleExpr, t, watchedValues, currency]
  )

  const buildSubmitData = useCallback(
    (values: ModelPricingFormValues) =>
      buildModelPricingSubmitData({
        values,
        resolvedBillingExpr,
        requestRuleExpr,
        pluginExpressions,
        editData,
        pluginVariants,
      }),
    [
      requestRuleExpr,
      resolvedBillingExpr,
      pluginExpressions,
      editData,
      pluginVariants,
    ]
  )

  useImperativeHandle(
    ref,
    () => ({
      commitDraft: async () => {
        if (
          formElementRef.current?.querySelector('[data-billing-invalid="true"]')
        ) {
          return null
        }
        const amounts =
          formElementRef.current?.querySelectorAll<HTMLInputElement>(
            'input[data-pricing-amount]'
          )
        if (amounts && [...amounts].some((input) => !input.reportValidity())) {
          return null
        }
        const isValid = await form.trigger()
        if (!isValid) return null
        return buildSubmitData(form.getValues())
      },
    }),
    [form, buildSubmitData]
  )

  const configureOrdinaryPricing = () => {
    const inheritedExpression = combineBillingExpr(
      resolvedBillingExpr,
      requestRuleExpr
    )
    setPluginExpressions((current) => {
      const next = { ...current }
      for (const variant of pluginVariants ?? []) {
        if (!variant.stale && !Object.hasOwn(next, variant.plugin_key)) {
          next[variant.plugin_key] = inheritedExpression
        }
      }
      return next
    })
    setOrdinaryPricingModel(watchedValues.name)
    setBillingExpr(
      taskUsageSchema?.image_count?.unit === 'count'
        ? 'tier("image", fixed(0)) * image_count'
        : DEFAULT_TOKEN_BILLING_EXPR
    )
    setRequestRuleExpr('')
    setEditorReloadToken((token) => token + 1)
  }

  const expressionEditor =
    usesTaskPricing && taskUsageSchema ? (
      <TaskUsagePricingEditor
        currency={currency}
        key={`${editorReloadToken}:${watchedValues.name}`}
        billingExpr={resolvedBillingExpr}
        requestRuleExpr={requestRuleExpr}
        usageSchema={taskUsageSchema}
        usageExamples={taskUsageExamples}
        onBillingExprChange={setBillingExpr}
        onRequestRuleExprChange={setRequestRuleExpr}
      />
    ) : (
      <TieredPricingEditor
        currency={currency}
        key={editorReloadToken}
        modelName={watchedValues.name}
        billingExpr={billingExpr}
        requestRuleExpr={requestRuleExpr}
        onBillingExprChange={setBillingExpr}
        onRequestRuleExprChange={setRequestRuleExpr}
      />
    )

  return (
    <div
      className={cn(
        'bg-background flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-xl border',
        className
      )}
    >
      {!embedded && (
        <div className='border-b p-4'>
          <div className='flex flex-wrap items-start justify-between gap-3'>
            <div className='min-w-0'>
              <h3 className='truncate text-base font-medium'>
                {isEditMode ? t('Edit model pricing') : t('Add model pricing')}
              </h3>
            </div>
          </div>
        </div>
      )}

      <Form {...form}>
        <form
          ref={formElementRef}
          onSubmit={(event) => event.preventDefault()}
          className='flex min-h-0 flex-1 flex-col'
          autoComplete='off'
        >
          <div
            role='region'
            aria-label={
              isEditMode ? t('Edit model pricing') : t('Add model pricing')
            }
            className='@container/pricing-editor min-h-0 flex-1 overflow-y-auto overscroll-contain p-4 pb-6'
          >
            {scrollHeader && (
              <div className='mb-4 space-y-3'>{scrollHeader}</div>
            )}
            <div className='grid min-w-0 items-start gap-4 @min-[960px]/pricing-editor:grid-cols-[minmax(0,1fr)_260px]'>
              <FieldGroup className='min-w-0'>
                {!embedded && (
                  <FormField
                    control={form.control}
                    name='name'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Model name')}</FormLabel>
                        <FormControl>
                          <Input
                            placeholder={t('gpt-4')}
                            {...field}
                            disabled={isEditMode}
                          />
                        </FormControl>
                        <FormDescription>
                          {t(
                            'The exact model identifier as used in API requests.'
                          )}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                )}

                <PricingCurrencySelector siteCurrency={siteCurrency} />

                <TaskPluginPricingEditor
                  key={`${editorReloadToken}:${watchedValues.name}`}
                  variants={pluginVariants ?? []}
                  expressions={pluginExpressions}
                  onChange={setPluginExpressions}
                  modelExpression={combineBillingExpr(
                    resolvedBillingExpr,
                    requestRuleExpr
                  )}
                  modelBillingMode='tiered_expr'
                  currency={currency}
                  ordinaryPricing={!usesTaskPricing}
                  onConfigureOrdinaryPricing={configureOrdinaryPricing}
                >
                  <FieldGroup className='gap-5'>{expressionEditor}</FieldGroup>
                </TaskPluginPricingEditor>
              </FieldGroup>

              <ModelPricingPreviewAside
                usesTaskPricing={usesTaskPricing}
                hasPluginVariants={Boolean(pluginVariants?.length)}
                previewRows={previewRows}
              />
            </div>
          </div>
          {onSave && (
            <div className='bg-background/95 supports-[backdrop-filter]:bg-background/80 shrink-0 border-t p-3 backdrop-blur'>
              <div className='flex flex-col-reverse gap-2 sm:flex-row sm:justify-end'>
                <Button
                  variant='brand'
                  type='button'
                  onClick={onSave}
                  disabled={isSaving}
                  className='w-full sm:w-auto'
                >
                  <Save data-icon='inline-start' />
                  {isSaving ? t('Saving...') : t('Save model prices')}
                </Button>
              </div>
            </div>
          )}
        </form>
      </Form>
    </div>
  )
})

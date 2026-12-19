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
import { useMutation } from '@tanstack/react-query'
import { MoreHorizontal, RotateCcw, Save, Undo2 } from 'lucide-react'
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTableRowActionMenu } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import {
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '@/components/settings/settings-form-layout'
import { Button } from '@/components/ui/button'
import { DropdownMenuItem } from '@/components/ui/dropdown-menu'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { getEnabledModels } from '@/features/channels/api'
import {
  buildPricingChanges,
  useModelPricing,
  useSaveModelPricing,
  type ModelPricingConfig,
} from '@/features/model-pricing/api'
import {
  ModelRatioVisualEditor,
  type ModelRatioVisualEditorHandle,
} from '@/features/model-pricing/editor/model-ratio-visual-editor'
import { PriceChangesDialog } from '@/features/model-pricing/editor/price-change-diff'
import {
  buildPriceChangeRows,
  pricingOptions,
} from '@/features/model-pricing/pricing'
import type { PricingKey, PricingOptions } from '@/features/model-pricing/types'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useMediaQuery } from '@/hooks/use-media-query'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { FormDirtyIndicator } from '../components/form-dirty-indicator'
import {
  SettingsPageActionsPortal,
  SettingsPageTitleStatusPortal,
} from '../components/settings-page-context'
import { useUpdateOption } from '../hooks/use-update-option'
import { normalizeJsonString } from '../models/utils'

const ToolPriceSettings = lazy(() =>
  import('./tool-price-settings').then((m) => ({
    default: m.ToolPriceSettings,
  }))
)
const UpstreamRatioSync = lazy(() =>
  import('@/features/model-pricing/editor/upstream-ratio-sync').then((m) => ({
    default: m.UpstreamRatioSync,
  }))
)

type ModelPricingTabId =
  | 'models'
  | 'unset-models'
  | 'tool-prices'
  | 'upstream-sync'

type PricingState = {
  options: PricingOptions
  exposeRatioEnabled: boolean
}

function normalizeOptions(
  raw?: Partial<PricingOptions> | null
): PricingOptions {
  return {
    ModelPrice: normalizeJsonString(raw?.ModelPrice),
    ModelRatio: normalizeJsonString(raw?.ModelRatio),
    CompletionRatio: normalizeJsonString(raw?.CompletionRatio),
    CacheRatio: normalizeJsonString(raw?.CacheRatio),
    CreateCacheRatio: normalizeJsonString(raw?.CreateCacheRatio),
    ImageRatio: normalizeJsonString(raw?.ImageRatio),
    AudioRatio: normalizeJsonString(raw?.AudioRatio),
    AudioCompletionRatio: normalizeJsonString(raw?.AudioCompletionRatio),
    'billing_setting.billing_mode': normalizeJsonString(
      raw?.['billing_setting.billing_mode']
    ),
    'billing_setting.billing_expr': normalizeJsonString(
      raw?.['billing_setting.billing_expr']
    ),
    'billing_setting.plugin_billing_expr': normalizeJsonString(
      raw?.['billing_setting.plugin_billing_expr']
    ),
  }
}

function buildStateFromBaseline(
  baseline: ModelPricingConfig,
  exposeRatioEnabled: boolean
): PricingState {
  return {
    options: normalizeOptions(baseline?.options),
    exposeRatioEnabled,
  }
}

export function ModelPricingSection(props: {
  exposeRatioEnabled: boolean
  toolPricesDefault: string
}) {
  const { t } = useTranslation()
  const isMobile = useMediaQuery('(max-width: 639px)')
  const silentUpdateOption = useUpdateOption({ silent: true })
  const verification = useSecureVerification()
  const { requestVerification } = verification
  const pricingQuery = useModelPricing()
  const savePricing = useSaveModelPricing()
  const [activeTab, setActiveTab] = useState<ModelPricingTabId>('models')
  const [baseline, setBaseline] = useState<ModelPricingConfig | null>(null)
  const [savedState, setSavedState] = useState<PricingState | null>(null)
  const [draftState, setDraftState] = useState<PricingState | null>(null)
  const draftStateRef = useRef<PricingState | null>(null)
  draftStateRef.current = draftState
  const [editorDirty, setEditorDirty] = useState(false)
  const [resetConfirmOpen, setResetConfirmOpen] = useState(false)
  const [saveConfirmOpen, setSaveConfirmOpen] = useState(false)
  const visualEditorRef = useRef<ModelRatioVisualEditorHandle>(null)

  const enabledModelsQuery = useAuthQuery({
    queryKey: ['channels', 'enabled-models'],
    queryFn: async () => requireServerSuccess(await getEnabledModels()),
    enabled: activeTab === 'unset-models',
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  })

  const resetMutation = useMutation({
    mutationFn: async () => {
      if (!baseline) return false
      const proof = await requestVerification({
        scope: 'adty.admin.pricing_policy',
        context: { action: 'model_pricing' },
        title: t('Confirm it is you'),
        description: t(
          'Resetting model pricing requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await savePricing.mutateAsync({
        changes: (baseline.entries ?? []).map((entry) => ({
          model_name: entry.model_name,
          expected_version: entry.version,
          pricing: {},
          reset: true,
        })),
        proofToken: proof.proof_token,
      })
      const refreshed = await pricingQuery.refetch()
      if (refreshed.data) {
        const next = buildStateFromBaseline(
          refreshed.data,
          props.exposeRatioEnabled
        )
        setBaseline(refreshed.data)
        setSavedState(next)
        setDraftState(next)
      }
      return true
    },
    onSuccess: (reset) => {
      if (!reset) return
      toast.success(t('Model prices reset successfully'))
      setResetConfirmOpen(false)
    },
    onError: (error) => handleServerError(error),
  })

  const isDirty = useMemo(() => {
    if (!savedState || !draftState) return false
    return (
      editorDirty ||
      savedState.exposeRatioEnabled !== draftState.exposeRatioEnabled ||
      JSON.stringify(savedState.options) !== JSON.stringify(draftState.options)
    )
  }, [savedState, draftState, editorDirty])

  useEffect(() => {
    if (!pricingQuery.data) return
    if (
      !baseline ||
      (!isDirty && !savePricing.isPending && !resetMutation.isPending)
    ) {
      const next = buildStateFromBaseline(
        pricingQuery.data,
        props.exposeRatioEnabled
      )
      setBaseline(pricingQuery.data)
      setSavedState(next)
      setDraftState(next)
    }
  }, [
    baseline,
    isDirty,
    pricingQuery.data,
    props.exposeRatioEnabled,
    resetMutation.isPending,
    savePricing.isPending,
  ])

  const changeRows = useMemo(() => {
    if (!savedState || !draftState) return []
    return buildPriceChangeRows(savedState.options, draftState.options)
  }, [savedState, draftState])

  const applyFieldPatchToDraft = useCallback(
    (base: PricingState, patch: Record<string, string>): PricingState => {
      const fieldMap: Record<string, PricingKey> = {
        ModelPrice: 'ModelPrice',
        ModelRatio: 'ModelRatio',
        CompletionRatio: 'CompletionRatio',
        CacheRatio: 'CacheRatio',
        CreateCacheRatio: 'CreateCacheRatio',
        ImageRatio: 'ImageRatio',
        AudioRatio: 'AudioRatio',
        AudioCompletionRatio: 'AudioCompletionRatio',
        BillingMode: 'billing_setting.billing_mode',
        BillingExpr: 'billing_setting.billing_expr',
        PluginBillingExpr: 'billing_setting.plugin_billing_expr',
        'billing_setting.billing_mode': 'billing_setting.billing_mode',
        'billing_setting.billing_expr': 'billing_setting.billing_expr',
        'billing_setting.plugin_billing_expr':
          'billing_setting.plugin_billing_expr',
      }
      const nextOptions = { ...base.options }
      let changed = false
      for (const [field, value] of Object.entries(patch)) {
        const targetKey = fieldMap[field]
        if (!targetKey) continue
        nextOptions[targetKey] = value
        changed = true
      }
      return changed ? { ...base, options: nextOptions } : base
    },
    []
  )

  const handleFieldChange = useCallback(
    (field: string, value: string) => {
      setDraftState((current) => {
        if (!current) return current
        const next = applyFieldPatchToDraft(current, { [field]: value })
        draftStateRef.current = next
        return next
      })
    },
    [applyFieldPatchToDraft]
  )

  const persistDraft = useCallback(
    async (overrideDraft?: PricingState | null) => {
      const activeDraft = overrideDraft ?? draftStateRef.current ?? draftState
      if (!baseline || !savedState || !activeDraft) return
      const normalizedDraft = normalizeOptions(activeDraft.options)
      const changes = buildPricingChanges(
        baseline,
        pricingOptions(savedState.options),
        pricingOptions(normalizedDraft)
      )
      const visibilityChanged =
        activeDraft.exposeRatioEnabled !== savedState.exposeRatioEnabled
      if (!changes.length && !visibilityChanged) {
        toast.info(t('No model price changes to save'))
        return
      }
      try {
        if (changes.length > 0) {
          const proof = await requestVerification({
            scope: 'adty.admin.pricing_policy',
            context: { action: 'model_pricing' },
            title: t('Confirm it is you'),
            description: t(
              'Updating model pricing requires a fresh verification.'
            ),
          })
          if (!proof?.proof_token) return
          await savePricing.mutateAsync({
            changes,
            proofToken: proof.proof_token,
          })
          const refreshed = await pricingQuery.refetch()
          if (refreshed.data) {
            setBaseline(refreshed.data)
          }
        }
        if (visibilityChanged) {
          await silentUpdateOption.mutateAsync({
            key: 'ExposeRatioEnabled',
            value: activeDraft.exposeRatioEnabled,
            silent: true,
          })
        }
        const nextSaved: PricingState = {
          options: normalizedDraft,
          exposeRatioEnabled: activeDraft.exposeRatioEnabled,
        }
        draftStateRef.current = nextSaved
        setSavedState(nextSaved)
        setDraftState(nextSaved)
        setSaveConfirmOpen(false)
        toast.success(t('Model pricing saved'))
      } catch (error) {
        handleServerError(error)
      }
    },
    [
      baseline,
      draftState,
      pricingQuery,
      requestVerification,
      savePricing,
      savedState,
      silentUpdateOption,
      t,
    ]
  )

  const handleRequestSave = useCallback(async () => {
    const committed = await visualEditorRef.current?.commitOpenEditor()
    if (committed === false) return
    let latestDraft = draftStateRef.current ?? draftState
    if (committed && typeof committed === 'object' && latestDraft) {
      latestDraft = applyFieldPatchToDraft(latestDraft, committed)
      draftStateRef.current = latestDraft
      setDraftState(latestDraft)
    }
    const nextChangeRows =
      savedState && latestDraft
        ? buildPriceChangeRows(savedState.options, latestDraft.options)
        : changeRows
    if (nextChangeRows.length > 0) {
      setSaveConfirmOpen(true)
      return
    }
    await persistDraft(latestDraft)
  }, [applyFieldPatchToDraft, changeRows, draftState, persistDraft, savedState])

  const handleDiscard = useCallback(() => {
    visualEditorRef.current?.closeEditor()
    if (savedState) setDraftState(savedState)
    setEditorDirty(false)
  }, [savedState])

  const isSaving = silentUpdateOption.isPending || savePricing.isPending
  const isModelTab = activeTab === 'models' || activeTab === 'unset-models'

  const renderModelTable = (filterMode: 'all' | 'unset') => {
    if (pricingQuery.isError) {
      return (
        <ErrorState
          description={pricingQuery.error.message}
          onRetry={() => void pricingQuery.refetch()}
        />
      )
    }
    if (!baseline || !savedState || !draftState) {
      return <LoadingState />
    }
    return (
      <div className='flex min-h-0 flex-1 flex-col gap-5'>
        {filterMode === 'all' && (
          <SettingsSwitchItem>
            <SettingsSwitchContent>
              <Label htmlFor='expose-ratio-enabled'>
                {t('Expose pricing ratios in API')}
              </Label>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Include model pricing ratio details in public pricing responses.'
                )}
              </p>
            </SettingsSwitchContent>
            <Switch
              id='expose-ratio-enabled'
              checked={draftState.exposeRatioEnabled}
              onCheckedChange={(checked) =>
                setDraftState((current) =>
                  current
                    ? { ...current, exposeRatioEnabled: checked }
                    : current
                )
              }
            />
          </SettingsSwitchItem>
        )}

        <SettingsPageActionsPortal>
          <div className='flex items-center gap-2'>
            <FormDirtyIndicator isDirty={isDirty} />
            {isMobile ? (
              <DataTableRowActionMenu
                ariaLabel={t('More actions')}
                trigger={
                  <Button type='button' variant='outline' size='icon-sm'>
                    <MoreHorizontal aria-hidden='true' />
                  </Button>
                }
              >
                <DropdownMenuItem
                  variant='destructive'
                  onClick={() => setResetConfirmOpen(true)}
                  disabled={resetMutation.isPending}
                >
                  <RotateCcw />
                  {t('Reset prices')}
                </DropdownMenuItem>
                {isDirty && (
                  <DropdownMenuItem onClick={handleDiscard} disabled={isSaving}>
                    <Undo2 />
                    {t('Discard changes')}
                  </DropdownMenuItem>
                )}
              </DataTableRowActionMenu>
            ) : (
              <>
                <Button
                  type='button'
                  variant='destructive'
                  size='sm'
                  onClick={() => setResetConfirmOpen(true)}
                  disabled={resetMutation.isPending}
                >
                  <RotateCcw data-icon='inline-start' />
                  {t('Reset prices')}
                </Button>
                {isDirty && (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    onClick={handleDiscard}
                    disabled={isSaving}
                  >
                    <Undo2 data-icon='inline-start' />
                    {t('Discard changes')}
                  </Button>
                )}
              </>
            )}
            <Button
              variant='brand'
              type='button'
              size='sm'
              onClick={() => void handleRequestSave()}
              disabled={isSaving || !isDirty}
            >
              <Save data-icon='inline-start' />
              {isSaving ? t('Saving...') : t('Save model prices')}
              {changeRows.length > 0 && (
                <span className='bg-primary-foreground/20 ml-0.5 rounded-full px-1.5 text-xs tabular-nums'>
                  {changeRows.length}
                </span>
              )}
            </Button>
          </div>
        </SettingsPageActionsPortal>

        <ModelRatioVisualEditor
          ref={visualEditorRef}
          savedModelPrice={savedState.options.ModelPrice}
          savedModelRatio={savedState.options.ModelRatio}
          savedCacheRatio={savedState.options.CacheRatio}
          savedCreateCacheRatio={savedState.options.CreateCacheRatio}
          savedCompletionRatio={savedState.options.CompletionRatio}
          savedImageRatio={savedState.options.ImageRatio}
          savedAudioRatio={savedState.options.AudioRatio}
          savedAudioCompletionRatio={savedState.options.AudioCompletionRatio}
          savedBillingMode={savedState.options['billing_setting.billing_mode']}
          savedBillingExpr={savedState.options['billing_setting.billing_expr']}
          savedPluginBillingExpr={
            savedState.options['billing_setting.plugin_billing_expr']
          }
          modelPrice={draftState.options.ModelPrice}
          modelRatio={draftState.options.ModelRatio}
          cacheRatio={draftState.options.CacheRatio}
          createCacheRatio={draftState.options.CreateCacheRatio}
          completionRatio={draftState.options.CompletionRatio}
          imageRatio={draftState.options.ImageRatio}
          audioRatio={draftState.options.AudioRatio}
          audioCompletionRatio={draftState.options.AudioCompletionRatio}
          billingMode={draftState.options['billing_setting.billing_mode']}
          billingExpr={draftState.options['billing_setting.billing_expr']}
          pluginBillingExpr={
            draftState.options['billing_setting.plugin_billing_expr']
          }
          candidateModelNames={
            filterMode === 'unset' ? enabledModelsQuery.data?.data : undefined
          }
          candidateModelsLoading={
            filterMode === 'unset' && enabledModelsQuery.isLoading
          }
          filterMode={filterMode}
          onSave={() => void handleRequestSave()}
          isSaving={isSaving}
          onEditorDirtyChange={setEditorDirty}
          onChange={handleFieldChange}
        />
      </div>
    )
  }

  const tabSwitcher = (
    <TabsList
      className={
        isMobile
          ? 'flex w-full justify-start overflow-x-auto'
          : 'grid w-fit max-w-full grid-cols-4'
      }
    >
      <TabsTrigger
        value='models'
        className={isMobile ? 'flex-none px-3' : undefined}
      >
        {t('Model prices')}
      </TabsTrigger>
      <TabsTrigger
        value='unset-models'
        className={isMobile ? 'flex-none px-3' : undefined}
      >
        {t('Unset price models')}
      </TabsTrigger>
      <TabsTrigger
        value='tool-prices'
        className={isMobile ? 'flex-none px-3' : undefined}
      >
        {t('Tool prices')}
      </TabsTrigger>
      <TabsTrigger
        value='upstream-sync'
        className={isMobile ? 'flex-none px-3' : undefined}
      >
        {t('Upstream price sync')}
      </TabsTrigger>
    </TabsList>
  )

  return (
    <>
      <Tabs
        value={activeTab}
        onValueChange={(value) => setActiveTab(value as ModelPricingTabId)}
        className='h-full min-h-0 gap-6'
      >
        {isMobile ? (
          tabSwitcher
        ) : (
          <SettingsPageTitleStatusPortal>
            {tabSwitcher}
          </SettingsPageTitleStatusPortal>
        )}

        <div
          aria-label={t('Model Pricing')}
          className='flex min-h-0 flex-1 flex-col overflow-auto'
        >
          <TabsContent
            value='models'
            className='flex min-h-0 flex-1 flex-col data-hidden:hidden'
          >
            {activeTab === 'models' && renderModelTable('all')}
          </TabsContent>
          <TabsContent
            value='unset-models'
            className='flex min-h-0 flex-1 flex-col data-hidden:hidden'
          >
            {activeTab === 'unset-models' && renderModelTable('unset')}
          </TabsContent>
          <TabsContent value='tool-prices' className='min-h-0 flex-1'>
            {activeTab === 'tool-prices' && (
              <Suspense fallback={<LoadingState />}>
                <ToolPriceSettings defaultValue={props.toolPricesDefault} />
              </Suspense>
            )}
          </TabsContent>
          <TabsContent
            value='upstream-sync'
            className='flex min-h-0 flex-1 flex-col data-hidden:hidden'
          >
            {activeTab === 'upstream-sync' && (
              <Suspense fallback={<LoadingState />}>
                <UpstreamRatioSync />
              </Suspense>
            )}
          </TabsContent>
        </div>
      </Tabs>

      {isModelTab && (
        <PriceChangesDialog
          open={saveConfirmOpen && !verification.isActive}
          onOpenChange={(nextOpen) => {
            if (!nextOpen && verification.isActive) return
            setSaveConfirmOpen(nextOpen)
          }}
          rows={changeRows}
          onConfirm={() => void persistDraft()}
          isLoading={isSaving}
        />
      )}

      <ConfirmDialog
        open={resetConfirmOpen && !verification.isActive}
        onOpenChange={(nextOpen) => {
          if (!nextOpen && verification.isActive) return
          setResetConfirmOpen(nextOpen)
        }}
        title={t('Reset all model prices?')}
        desc={t(
          'This will clear custom pricing ratios and revert to upstream defaults.'
        )}
        destructive
        isLoading={resetMutation.isPending}
        handleConfirm={() => resetMutation.mutate()}
        confirmText={t('Reset')}
      />

      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}

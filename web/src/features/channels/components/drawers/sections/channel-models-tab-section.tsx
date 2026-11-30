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
import { Copy, Eraser, FileText, Route, Settings, Sparkles } from 'lucide-react'
import { useMemo } from 'react'
import { type Control, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { MultiSelect, type Option } from '@/components/multi-select'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Separator } from '@/components/ui/separator'
import { Skeleton } from '@/components/ui/skeleton'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { PluginIcon } from '@/components/plugin-icon'

import type { TaskPluginOption } from '../../../api'
import {
  CHANNEL_TYPE_NEW_API,
  FIELD_DESCRIPTIONS,
  FIELD_PLACEHOLDERS,
  MODEL_FETCHABLE_TYPES,
} from '../../../constants'
import type { ChannelFormValues } from '../../../lib'
import { supportsNewAPIUpstream } from '../../../lib/channel-plugin-extensions'
import { ChannelPluginExtensions } from '../../channel-plugin-extensions'
import {
  formatModelNames,
  type ModelMappingGuardrail,
  type PrefillGroupOption,
} from '../channel-mutate-helpers'
import { ChannelModelsDiscoveryPanel } from './channel-models-discovery-panel'
import { ChannelModelsSection } from './channel-models-section'

type ModelDiscoveryView = {
  status: 'idle' | 'loading' | 'success' | 'error' | 'stale'
  models: string[]
  error?: unknown
}

type ChannelModelsTabSectionProps = {
  control: Control<ChannelFormValues>
  currentType: number
  isEditing: boolean
  isBatchMode: boolean
  previewModels: boolean
  showProviderPicker: boolean
  canConfigureProvider: boolean
  canBindTaskPlugin: boolean
  canHavePluginExtensions: boolean
  canDiscoverModels: boolean
  allTaskPlugins: TaskPluginOption[]
  taskPluginOptionsSuccess: boolean
  taskPluginOptionsLoading: boolean
  taskPluginOptionsError: boolean
  onRetryTaskPlugins: () => void
  pluginExtensions: TaskPluginOption[]
  currentModelsArray: string[]
  initialModels: string[]
  basicModelsCount: number
  modelOptions: Option[]
  modelMappingGuardrail: ModelMappingGuardrail
  mappingCount: number
  redirectModelList: string[]
  redirectModelKeyList: string[]
  upstreamAliases: Record<string, string>
  discovery: ModelDiscoveryView
  viewportWide: boolean
  redirectPanelOpen: boolean
  prefillGroups: PrefillGroupOption[]
  availableGroups: string[] | undefined
  isLoadingGroups: boolean
  onTaskExtendPluginKeysChange: (keys: string[]) => void
  onModelsChange: (selected: string[]) => void
  onUpdateModels: (models: string[], merge?: boolean) => void
  onOpenModelConfiguration: (config: { pluginKey?: string }) => void
  onOpenRoutingSection: () => void
  onFetchModels: () => Promise<void> | void
  onFetchedRedirect: (model: string) => void
  onToggleRedirectPanel: () => void
  onOpenUpstreamBatchMapping: () => void
  onFillRelatedModels: () => void
  onCopyModels: () => void
  onClearModels: () => void
  onAddPrefillGroup: (group: PrefillGroupOption) => void
}

export function ChannelModelsTabSection(props: ChannelModelsTabSectionProps) {
  const { t } = useTranslation()
  const groupDisplay = useGroupDisplay()

  const currentGroups = useWatch({
    control: props.control,
    name: 'group',
  })

  const groupOptions = useMemo(() => {
    if (!props.availableGroups) return []
    const allGroups = new Set([
      ...props.availableGroups,
      ...(currentGroups || []),
    ])
    return [...allGroups].sort(groupDisplay.compare).map((group) => ({
      value: group,
      label: groupDisplay.name(group),
    }))
  }, [props.availableGroups, currentGroups, groupDisplay])

  const taskPluginExtensionOptions = useMemo(
    () =>
      props.allTaskPlugins.filter(supportsNewAPIUpstream).map((plugin) => ({
        value: plugin.key,
        label: plugin.name,
        hint: plugin.key,
        icon: <PluginIcon plugin={plugin} size={16} />,
      })),
    [props.allTaskPlugins]
  )

  return (
    <div className='scroll-mt-4'>
      <ChannelModelsSection>
        <div className='space-y-5'>
          <div className='border-border/60 bg-muted/10 rounded-lg border p-4'>
            {props.currentType === CHANNEL_TYPE_NEW_API &&
              props.canBindTaskPlugin &&
              props.taskPluginOptionsSuccess &&
              !props.showProviderPicker && (
                <FormField
                  control={props.control}
                  name='task_extend_plugin_keys'
                  render={({ field }) => (
                    <FormItem className='mb-4'>
                      <FormLabel>{t('Upstream task plugins')}</FormLabel>
                      <FormControl>
                        <MultiSelect
                          options={taskPluginExtensionOptions}
                          selected={field.value ?? []}
                          onChange={props.onTaskExtendPluginKeysChange}
                          placeholder={t(
                            'Select the task plugins installed on the upstream gateway'
                          )}
                          maxVisibleChips={8}
                          disabled={!props.canConfigureProvider}
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'This channel serves the models of every selected plugin. The upstream New API gateway must have the same plugins installed.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
            <FormField
              control={props.control}
              name='models'
              render={() => (
                <FormItem
                  role='group'
                  aria-label={t('Models')}
                  className='space-y-3'
                >
                  <div className='flex items-start justify-between gap-3'>
                    <div className='min-w-0 space-y-1'>
                      <FormLabel required>{t('Models')}</FormLabel>
                      <FormDescription>
                        {t(FIELD_DESCRIPTIONS.MODELS)}
                      </FormDescription>
                    </div>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      onClick={() => props.onOpenModelConfiguration({})}
                      disabled={
                        props.currentModelsArray.length === 0 &&
                        !props.pluginExtensions.some(
                          (plugin) => plugin.models.length > 0
                        )
                      }
                    >
                      <Settings className='mr-2 h-4 w-4' aria-hidden='true' />
                      {t('Configure Models')}
                    </Button>
                  </div>
                  <FormControl>
                    <MultiSelect
                      options={props.modelOptions}
                      selected={props.currentModelsArray}
                      onChange={props.onModelsChange}
                      placeholder={t('Select models or add custom ones')}
                      allowCreate
                      createLabel='Add custom model "{{value}}"'
                      maxVisibleChips={8}
                      copyChipOnClick
                    />
                  </FormControl>
                  <div className='text-muted-foreground flex flex-wrap items-center gap-x-2 gap-y-1 text-xs'>
                    <Route className='size-3.5 shrink-0' aria-hidden='true' />
                    {props.mappingCount > 0 && (
                      <span>
                        {t('{{count}} model(s) redirected', {
                          count: props.mappingCount,
                        })}
                      </span>
                    )}
                    <Button
                      type='button'
                      variant='link'
                      size='sm'
                      className='h-auto p-0 text-xs'
                      onClick={props.onOpenRoutingSection}
                    >
                      {props.mappingCount > 0
                        ? t('Edit mapping')
                        : t('Set up model redirects')}
                    </Button>
                  </div>
                  {props.canBindTaskPlugin &&
                    props.canHavePluginExtensions &&
                    !props.showProviderPicker && (
                      <>
                        {props.taskPluginOptionsLoading && (
                          <LoadingState
                            inline
                            message={t('Loading plugins...')}
                          />
                        )}
                        {props.taskPluginOptionsError && (
                          <ErrorState
                            className='min-h-0 p-3'
                            title={t('Failed to load plugins')}
                            onRetry={props.onRetryTaskPlugins}
                          />
                        )}
                        <ChannelPluginExtensions
                          plugins={props.pluginExtensions}
                          selected={props.currentModelsArray}
                          onConfigure={(pluginKey) =>
                            props.onOpenModelConfiguration({ pluginKey })
                          }
                        />
                      </>
                    )}
                  {props.modelMappingGuardrail.exposedTargetModels.length >
                    0 && (
                    <Alert className='border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-50'>
                      <AlertDescription className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
                        <span>
                          {t('The mapped upstream model(s)')}{' '}
                          {formatModelNames(
                            props.modelMappingGuardrail.exposedTargetModels
                          )}{' '}
                          {t(
                            'are also listed here. Remove them from Models to keep the `/v1/models` response user-friendly and hide vendor-specific names.'
                          )}
                        </span>
                        <div className='flex shrink-0 flex-wrap gap-2'>
                          <Button
                            type='button'
                            variant='outline'
                            size='sm'
                            onClick={() => {
                              const hiddenTargets = new Set(
                                props.modelMappingGuardrail.exposedTargetModels
                              )
                              props.onUpdateModels(
                                props.currentModelsArray.filter(
                                  (model) => !hiddenTargets.has(model)
                                )
                              )
                            }}
                          >
                            {t('Remove mapped targets')}
                          </Button>
                          <Button
                            type='button'
                            variant='ghost'
                            size='sm'
                            onClick={props.onOpenRoutingSection}
                          >
                            {t('View mapping')}
                          </Button>
                        </div>
                      </AlertDescription>
                    </Alert>
                  )}
                  <FormMessage />
                </FormItem>
              )}
            />

            {MODEL_FETCHABLE_TYPES.has(props.currentType) && (
              <ChannelModelsDiscoveryPanel
                discovery={props.discovery}
                isEditing={props.isEditing}
                isBatchMode={props.isBatchMode}
                previewModels={props.previewModels}
                currentModelsArray={props.currentModelsArray}
                initialModels={props.initialModels}
                redirectModelList={props.redirectModelList}
                redirectModelKeyList={props.redirectModelKeyList}
                upstreamAliases={props.upstreamAliases}
                viewportWide={props.viewportWide}
                redirectPanelOpen={props.redirectPanelOpen}
                onModelsChange={props.onModelsChange}
                onFetchModels={props.onFetchModels}
                onFetchedRedirect={props.onFetchedRedirect}
                onToggleRedirectPanel={props.onToggleRedirectPanel}
                onOpenUpstreamBatchMapping={props.onOpenUpstreamBatchMapping}
              />
            )}

            <Separator className='my-4' />

            <div className='space-y-3'>
              <div>
                <p className='text-sm font-medium'>{t('Quick actions')}</p>
                <p className='text-dim text-[12.5px]'>
                  {t(
                    'Use presets or upstream discovery to populate the model list faster.'
                  )}
                </p>
              </div>
              <div className='flex flex-wrap gap-2'>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={props.onFillRelatedModels}
                  disabled={props.basicModelsCount === 0}
                >
                  <FileText className='mr-2 h-4 w-4' aria-hidden='true' />
                  {t('Fill Related Models')}
                </Button>
                {MODEL_FETCHABLE_TYPES.has(props.currentType) && (
                  <>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      onClick={props.onFetchModels}
                      disabled={
                        !props.canDiscoverModels ||
                        props.discovery.status === 'loading'
                      }
                    >
                      <Sparkles className='mr-2 h-4 w-4' aria-hidden='true' />
                      {t('Fetch from Upstream')}
                    </Button>
                    {!props.canDiscoverModels && (
                      <span className='text-muted-foreground basis-full text-xs'>
                        {t('No permission to perform this action')}
                      </span>
                    )}
                  </>
                )}
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={props.onCopyModels}
                  disabled={props.currentModelsArray.length === 0}
                >
                  <Copy className='mr-2 h-4 w-4' aria-hidden='true' />
                  {t('Copy All')}
                </Button>
                <Button
                  type='button'
                  variant='ghost'
                  size='sm'
                  onClick={props.onClearModels}
                  disabled={props.currentModelsArray.length === 0}
                >
                  <Eraser className='mr-2 h-4 w-4' aria-hidden='true' />
                  {t('Clear All')}
                </Button>
              </div>
              {props.prefillGroups.length > 0 && (
                <div className='flex flex-wrap items-center gap-2'>
                  <span className='text-muted-foreground text-xs'>
                    {t('Preset groups')}:
                  </span>
                  {props.prefillGroups.map((group) => (
                    <Button
                      key={group.id}
                      type='button'
                      variant='secondary'
                      size='sm'
                      onClick={() => props.onAddPrefillGroup(group)}
                    >
                      {group.name}
                    </Button>
                  ))}
                </div>
              )}
            </div>
          </div>

          <div className='border-border/60 rounded-lg border p-4'>
            <FormField
              control={props.control}
              name='group'
              render={({ field }) => (
                <FormItem className='space-y-3'>
                  <div className='space-y-1'>
                    <FormLabel required>{t('Groups')}</FormLabel>
                    <FormDescription>
                      {t(FIELD_DESCRIPTIONS.GROUP)}
                    </FormDescription>
                  </div>
                  <FormControl>
                    {props.isLoadingGroups ? (
                      <Skeleton className='h-10 w-full' />
                    ) : (
                      <MultiSelect
                        options={groupOptions}
                        selected={[...field.value].sort(groupDisplay.compare)}
                        onChange={field.onChange}
                        placeholder={t(FIELD_PLACEHOLDERS.GROUP)}
                      />
                    )}
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>
        </div>
      </ChannelModelsSection>
    </div>
  )
}

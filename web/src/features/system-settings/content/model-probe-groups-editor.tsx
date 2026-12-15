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
import {
  ChevronDown,
  Layers,
  Loader2,
  Play,
  Plus,
  Trash2,
  X,
} from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ContentSection } from '@/components/layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { ComboboxInput } from '@/components/ui/combobox-input'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { simulatedUptime } from '@/features/model-status/lib/channel-monitoring'
import {
  CHANNEL_PLATFORMS,
  formatSuccessRate,
  getPlatformMeta,
} from '@/features/model-status/lib/channel-status'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import { usePreviewHour } from '../hooks/use-preview-hour'
import {
  canBindSource,
  missingRegion,
  type OfficialSource,
  type GroupStatistics,
} from './model-probe-sources'
import {
  groupError,
  canKeepMissingModel,
  usesSource,
  usesTraffic,
  modelsForMode,
  parseProbeType,
  sortSelectableModels,
  unassignedSecondaryModels,
  type EditableProbeGroup,
  type ProbeModelCatalog,
} from './model-probe-types'

interface GroupActionButtonsProps {
  modelsReady: boolean
  primaryVariant: 'brand' | 'outline'
  hasUnaddedGroups: boolean
  onOpenAddGroup: () => void
  onAddAllGroups: () => void
}

function GroupActionButtons(props: GroupActionButtonsProps) {
  const { t } = useTranslation()
  return (
    <>
      <Button
        type='button'
        variant={props.primaryVariant}
        size='sm'
        onClick={props.onOpenAddGroup}
      >
        <Plus className='size-4' aria-hidden='true' />
        {t('Add Group')}
      </Button>
      {props.hasUnaddedGroups && (
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={!props.modelsReady}
          onClick={props.onAddAllGroups}
        >
          <Layers className='size-4' aria-hidden='true' />
          {t('Add all groups')}
        </Button>
      )}
    </>
  )
}

interface ProbeGroupCardProps {
  sources: OfficialSource[]
  platforms: { value: string; label: string }[]
  statistics?: GroupStatistics
  suggestion?: OfficialSource
  error?: string
  keepMissingModel: boolean
  previewHour: number
  activeEnabled: boolean
  canProbe: boolean
  group: EditableProbeGroup
  displayName: string
  expanded: boolean
  catalog?: ProbeModelCatalog
  isProbing: boolean
  hasUnsavedChanges: boolean
  onToggleExpand: () => void
  onChange: (next: EditableProbeGroup) => void
  onDelete: () => void
  onProbeGroup: () => void
}

function simulatedSuccessRate(groupId: string, hour: number): string {
  return formatSuccessRate(simulatedUptime(groupId, hour))
}

function ProbeGroupCard(props: ProbeGroupCardProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const group = props.group
  const source = props.sources.find((item) => item.id === group.sourceId)
  const inherited = usesSource(group.monitorMode) ? source?.platform : undefined
  const platform = group.platform || inherited
  const modeLabels = {
    official: t('Official status'),
    traffic: t('Real traffic'),
    hybrid: t('Official and traffic'),
    active: t('Paid active probes'),
  }
  const samples = props.statistics
  const groupKey = props.group.groupId
  const candidates =
    props.catalog && modelsForMode(props.catalog, group.monitorMode)
  const options = useMemo(
    () =>
      sortSelectableModels(candidates ?? {}, groupKey, group.probeModel).map(
        (modelName) => ({ value: modelName, label: modelName })
      ),
    [candidates, groupKey, group.probeModel]
  )
  const staleModel =
    !!candidates &&
    !!group.probeModel &&
    !options.some((option) => option.value === group.probeModel)
  const missingModel = !group.probeModel && !props.keepMissingModel
  const retired = props.catalog
    ? unassignedSecondaryModels(group, props.catalog.assigned[groupKey] ?? [])
    : []

  const updateField = <K extends keyof EditableProbeGroup>(
    key: K,
    value: EditableProbeGroup[K]
  ) => {
    props.onChange({
      ...props.group,
      [key]: value,
    })
  }

  const headerTitle =
    props.group.categoryName.trim() || props.displayName || t('Untitled Group')

  const platformLabelKey = platform
    ? getPlatformMeta(platform).labelKey
    : undefined

  const statusLabels = {
    disabled: t('Traffic monitoring disabled'),
    unavailable: t('Traffic statistics unavailable'),
    no_data: t('No traffic data'),
    insufficient_samples: t('Insufficient samples'),
    available: t('Sample minimum met'),
  }
  return (
    <Card
      role='group'
      aria-label={headerTitle}
      className={cn(
        'gap-3 rounded-[14px] py-3 shadow-none',
        !group.enabled && 'opacity-75'
      )}
    >
      <div className='flex items-center justify-between gap-3 px-4'>
        <div className='flex min-w-0 flex-wrap items-center gap-2'>
          <h4 className='max-w-full truncate font-semibold' title={headerTitle}>
            {headerTitle}
          </h4>
          {platformLabelKey && (
            <Badge variant='secondary' className='max-w-full'>
              <span className='truncate'>{t(platformLabelKey)}</span>
            </Badge>
          )}
          <Badge variant='outline' className='max-w-full'>
            {modeLabels[group.monitorMode]}
          </Badge>
          {group.monitorMode === 'active' && group.probeType === 'image' && (
            <Badge variant='secondary'>{t('Image')}</Badge>
          )}
        </div>
        <div className='flex shrink-0 items-center gap-3'>
          <Switch
            checked={group.enabled}
            onCheckedChange={(checked) => updateField('enabled', checked)}
            aria-label={t('Monitor {{group}}', { group: headerTitle })}
          />
          <Button
            type='button'
            variant='ghost'
            size='sm'
            onClick={props.onDelete}
            className='text-muted-foreground hover:text-destructive size-8 p-0'
            aria-label={t('Delete')}
          >
            <Trash2 className='size-4' aria-hidden='true' />
          </Button>
        </div>
      </div>
      <CardContent className='space-y-3'>
        <div className='grid gap-3 md:grid-cols-2'>
          <div className='min-w-0 space-y-1.5'>
            <Label htmlFor={`${group.localId}-probe-model`}>
              {t('Monitored model')}
            </Label>
            <div className='flex items-center gap-1'>
              <div className='min-w-0 flex-1'>
                <ComboboxInput
                  id={`${group.localId}-probe-model`}
                  options={options}
                  value={group.probeModel}
                  onValueChange={(name) => updateField('probeModel', name)}
                  placeholder={t('Search models...')}
                  disabled={options.length === 0}
                  aria-invalid={group.enabled && (staleModel || missingModel)}
                />
              </div>
              {group.probeModel && (
                <Button
                  variant='ghost'
                  size='icon-sm'
                  type='button'
                  onClick={() => updateField('probeModel', '')}
                  className='text-muted-foreground hover:text-destructive'
                  aria-label={`${t('Clear')} ${group.probeModel}`}
                >
                  <X aria-hidden='true' />
                </Button>
              )}
            </div>
          </div>
          {group.monitorMode !== 'active' && (
            <div className='min-w-0 space-y-1.5'>
              <Label htmlFor={`${group.localId}-source`}>
                {t('Official source')}
              </Label>
              <NativeSelect
                className='w-full'
                id={`${group.localId}-source`}
                value={usesSource(group.monitorMode) ? group.sourceId : ''}
                aria-invalid={usesSource(group.monitorMode) && !source}
                onChange={(e) => {
                  const sourceId = e.target.value
                  let monitorMode = group.monitorMode
                  if (sourceId && monitorMode === 'traffic') {
                    monitorMode = 'hybrid'
                  } else if (!sourceId && monitorMode === 'hybrid') {
                    monitorMode = 'traffic'
                  }
                  props.onChange({
                    ...group,
                    monitorMode,
                    sourceId,
                    autoSource: false,
                  })
                }}
              >
                <NativeSelectOption value=''>
                  {group.monitorMode === 'official'
                    ? t('Select an official source')
                    : t('No official source')}
                </NativeSelectOption>
                {props.sources.map((item) => (
                  <NativeSelectOption
                    value={item.id}
                    key={item.id}
                    disabled={!canBindSource(item)}
                  >
                    {item.platform} · {item.name} ({item.id})
                    {item.enabled ? '' : ` · ${t('Disabled')}`}
                    {missingRegion(item) && ` · ${t('Region required')}`}
                    {item.region && ` · ${item.region}`}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
              {usesSource(group.monitorMode) && source && !source.enabled && (
                <p className='text-dim text-xs'>
                  {t('This official source is disabled.')}
                </p>
              )}
            </div>
          )}
        </div>
        {props.suggestion && !source && group.monitorMode !== 'active' && (
          <p className='text-dim text-xs wrap-anywhere'>
            {t('Suggested source: {{name}}', {
              name: props.suggestion.name,
            })}{' '}
            {missingRegion(props.suggestion) &&
              t('Set a region on this source before binding it.')}
          </p>
        )}
        {!group.probeModel && (props.keepMissingModel || !group.enabled) && (
          <p className='text-muted-foreground text-sm'>
            {t(
              'This group has no monitoring model. Select one before re-enabling it.'
            )}
          </p>
        )}
        {props.error && (
          <p role='alert' className='text-destructive text-sm wrap-anywhere'>
            {props.error}
          </p>
        )}
        {retired.length > 0 && group.legacy && (
          <div className='flex flex-wrap items-center gap-2'>
            {!group.enabled && (
              <span className='text-dim text-sm wrap-anywhere'>
                {t('Unassigned models: {{models}}', {
                  models: retired.join(', '),
                })}
              </span>
            )}
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() =>
                updateField('legacy', {
                  ...group.legacy,
                  models: group.legacy?.models?.filter(
                    (model) => !retired.includes(model)
                  ),
                })
              }
            >
              {t('Remove unassigned models')}
            </Button>
          </div>
        )}
        <div className='flex flex-wrap items-center justify-between gap-2'>
          {usesTraffic(group.monitorMode) && group.enabled && samples && (
            <p className='text-dim text-xs tabular-nums'>
              {(samples.trafficDataStatus === 'available' ||
                samples.trafficDataStatus === 'insufficient_samples') && (
                <>
                  {t('Last 24h · {{success}} successful · {{failure}} failed', {
                    success: formatNumber(samples.success, locale),
                    failure: formatNumber(samples.failure, locale),
                  })}
                  {' · '}
                </>
              )}
              {statusLabels[samples.trafficDataStatus]}
            </p>
          )}
          <span className='text-muted-foreground border-border rounded-md border border-dashed px-2 py-1 text-xs tabular-nums'>
            {t('Simulated success rate preview: {{rate}}', {
              rate: simulatedSuccessRate(groupKey, props.previewHour),
            })}
          </span>
        </div>
        <Collapsible open={props.expanded} onOpenChange={props.onToggleExpand}>
          <CollapsibleTrigger
            render={
              <Button
                type='button'
                size='sm'
                variant='ghost'
                className='text-muted-foreground -ml-2'
              />
            }
            aria-label={`${t('Advanced settings')} · ${headerTitle}`}
          >
            {t('Advanced settings')}
            <ChevronDown
              aria-hidden='true'
              className={cn(
                'transition-transform',
                props.expanded && 'rotate-180'
              )}
            />
          </CollapsibleTrigger>
          <CollapsibleContent className='space-y-3 pt-3'>
            <div className='grid gap-4 md:grid-cols-2'>
              <div className='space-y-1.5'>
                <Label
                  htmlFor={`${props.group.localId}-name`}
                  className='text-xs font-medium'
                >
                  {t('Display Name (optional)')}
                </Label>
                <Input
                  id={`${props.group.localId}-name`}
                  value={props.group.categoryName}
                  onChange={(e) => updateField('categoryName', e.target.value)}
                  placeholder={props.displayName}
                  maxLength={50}
                />
              </div>

              <div className='space-y-1.5'>
                <Label
                  htmlFor={`${props.group.localId}-description`}
                  className='text-xs font-medium'
                >
                  {t('Description (optional)')}
                </Label>
                <Input
                  id={`${props.group.localId}-description`}
                  value={props.group.description}
                  onChange={(e) => updateField('description', e.target.value)}
                  placeholder={t('Optional group status note')}
                  maxLength={200}
                />
              </div>

              <div className='space-y-1.5'>
                <Label
                  htmlFor={`${props.group.localId}-platform`}
                  className='text-xs font-medium'
                >
                  {t('Platform')}
                </Label>
                <ComboboxInput
                  id={`${group.localId}-platform`}
                  value={group.platform}
                  allowCustomValue
                  options={props.platforms}
                  placeholder={
                    inherited
                      ? t('Inherit from source ({{platform}})', {
                          platform: inherited,
                        })
                      : t('Auto')
                  }
                  onValueChange={(value) => updateField('platform', value)}
                />
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor={`${group.localId}-mode`}>
                  {t('Monitoring mode')}
                </Label>
                <NativeSelect
                  className='w-full'
                  id={`${group.localId}-mode`}
                  value={group.monitorMode}
                  onChange={(e) => {
                    const monitorMode = e.target
                      .value as EditableProbeGroup['monitorMode']
                    props.onChange({
                      ...group,
                      monitorMode,
                      autoSource: false,
                      sourceId: usesSource(monitorMode) ? group.sourceId : '',
                    })
                  }}
                >
                  {Object.entries(modeLabels).map(([mode, label]) => (
                    <NativeSelectOption key={mode} value={mode}>
                      {label}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
              {usesTraffic(group.monitorMode) && (
                <div className='space-y-1.5'>
                  <Label htmlFor={`${group.localId}-scope`}>
                    {t('Traffic scope')}
                  </Label>
                  <NativeSelect
                    className='w-full'
                    id={`${group.localId}-scope`}
                    value={group.trafficScope}
                    onChange={(e) =>
                      updateField(
                        'trafficScope',
                        e.target.value === 'group' ? 'group' : 'model'
                      )
                    }
                  >
                    <NativeSelectOption value='model'>
                      {t('Selected model only')}
                    </NativeSelectOption>
                    <NativeSelectOption value='group'>
                      {t('All models in this group')}
                    </NativeSelectOption>
                  </NativeSelect>
                </div>
              )}
              {group.monitorMode === 'active' && (
                <div className='space-y-1.5'>
                  <Label
                    htmlFor={`${props.group.localId}-probe-type`}
                    className='text-xs font-medium'
                  >
                    {t('Probe Type')}
                  </Label>
                  <NativeSelect
                    id={`${props.group.localId}-probe-type`}
                    value={props.group.probeType}
                    onChange={(e) =>
                      updateField('probeType', parseProbeType(e.target.value))
                    }
                    className='w-full'
                  >
                    <NativeSelectOption value=''>
                      {t('Auto')}
                    </NativeSelectOption>
                    <NativeSelectOption value='text'>
                      {t('Text')}
                    </NativeSelectOption>
                    <NativeSelectOption value='image'>
                      {t('Image')}
                    </NativeSelectOption>
                  </NativeSelect>
                </div>
              )}
            </div>
            {group.monitorMode === 'active' && (
              <Button
                type='button'
                variant='outline'
                size='sm'
                aria-label={t('Probe Group')}
                onClick={props.onProbeGroup}
                disabled={
                  props.isProbing ||
                  !group.enabled ||
                  !props.canProbe ||
                  !props.group.groupId ||
                  !group.probeModel ||
                  staleModel ||
                  props.hasUnsavedChanges
                }
                title={
                  props.hasUnsavedChanges
                    ? t('Please save settings before probing')
                    : undefined
                }
                className='h-8 gap-1.5 text-xs'
              >
                {props.isProbing ? (
                  <Loader2
                    className='size-3.5 animate-spin'
                    aria-hidden='true'
                  />
                ) : (
                  <Play className='size-3.5' aria-hidden='true' />
                )}
                <span>{t('Probe Group')}</span>
              </Button>
            )}
            {group.monitorMode === 'active' && !props.activeEnabled && (
              <p className='text-dim text-xs'>
                {t(
                  'Enable monitoring and paid active probes to run this group.'
                )}
              </p>
            )}
          </CollapsibleContent>
        </Collapsible>
      </CardContent>
    </Card>
  )
}

export interface ModelProbeGroupsEditorProps {
  groups: EditableProbeGroup[]
  groupDisplayNames: Map<string, string>
  expandedIds: Record<string, boolean>
  catalog?: ProbeModelCatalog
  sources: OfficialSource[]
  statistics: GroupStatistics[]
  suggestions?: Record<string, string>
  baseline: EditableProbeGroup[]
  modelsReady: boolean
  activeEnabled: boolean
  canProbe: boolean
  probing: boolean
  hasChanges: boolean
  hasUnaddedGroups: boolean
  onOpenAddGroup: () => void
  onAddAllGroups: () => void
  onToggleExpand: (localId: string) => void
  onUpdateGroup: (next: EditableProbeGroup) => void
  onDeleteGroup: (localId: string) => void
  onProbeGroup: (group: EditableProbeGroup) => void
}

export function ModelProbeGroupsEditor(props: ModelProbeGroupsEditorProps) {
  const { t } = useTranslation()
  const previewHour = usePreviewHour()
  const [deleteTargetId, setDeleteTargetId] = useState<string | null>(null)

  // Older statistics responses leave groupId blank but preserve configuration
  // order. Match before sorting the cards and discard incomplete legacy sets.
  const statistics = useMemo(() => {
    const named = props.statistics.filter((row) => row.groupId)
    const unnamed = props.statistics.filter((row) => !row.groupId)
    if (!unnamed.length) return named
    const legacy = props.baseline.filter(
      (group) =>
        group.implicitId && group.enabled && usesTraffic(group.monitorMode)
    )
    if (
      legacy.length !== unnamed.length ||
      unnamed.some(
        (row, index) =>
          row.trafficScope !== legacy[index].trafficScope ||
          row.probeModel !== legacy[index].probeModel
      )
    ) {
      return named
    }
    return [
      ...named,
      ...unnamed.map((row, index) => ({
        ...row,
        groupId: legacy[index].groupId,
      })),
    ]
  }, [props.baseline, props.statistics])

  const platforms = useMemo(() => {
    const ids = new Set([
      ...props.sources.map((item) => item.platform),
      ...props.groups.map((item) => item.platform),
      ...CHANNEL_PLATFORMS.map((item) => item.id),
    ])
    return [...ids]
      .filter(Boolean)
      .map((value) => ({ value, label: t(getPlatformMeta(value).labelKey) }))
  }, [props.sources, props.groups, t])
  const handleConfirmDelete = () => {
    if (!deleteTargetId) return
    props.onDeleteGroup(deleteTargetId)
    setDeleteTargetId(null)
  }

  return (
    <>
      <ContentSection
        title={t('Groups')}
        actions={
          props.groups.length > 0 && (
            <GroupActionButtons
              primaryVariant='outline'
              modelsReady={props.modelsReady}
              hasUnaddedGroups={props.hasUnaddedGroups}
              onOpenAddGroup={props.onOpenAddGroup}
              onAddAllGroups={props.onAddAllGroups}
            />
          )
        }
      >
        {props.groups.length === 0 ? (
          <div className='border-border bg-card rounded-[14px] border'>
            <EmptyState
              title={t('No monitored groups configured')}
              description={t(
                'Add a system group and choose how to monitor its availability.'
              )}
              action={
                <div className='flex flex-wrap items-center justify-center gap-2'>
                  <GroupActionButtons
                    primaryVariant='brand'
                    modelsReady={props.modelsReady}
                    hasUnaddedGroups={props.hasUnaddedGroups}
                    onOpenAddGroup={props.onOpenAddGroup}
                    onAddAllGroups={props.onAddAllGroups}
                  />
                </div>
              }
            />
          </div>
        ) : (
          <div className='space-y-3'>
            {props.groups.map((group) => (
              <ProbeGroupCard
                key={group.localId}
                group={group}
                previewHour={previewHour}
                keepMissingModel={canKeepMissingModel(group, props.baseline)}
                displayName={
                  (group.groupId
                    ? props.groupDisplayNames.get(group.groupId)
                    : undefined) ?? ''
                }
                expanded={Boolean(props.expandedIds[group.localId])}
                catalog={props.catalog}
                platforms={platforms}
                activeEnabled={props.activeEnabled}
                canProbe={props.canProbe}
                statistics={statistics.find(
                  (item) =>
                    item.groupId === group.groupId &&
                    item.trafficScope === group.trafficScope &&
                    (group.trafficScope === 'group' ||
                      (!!group.probeModel &&
                        item.probeModel === group.probeModel))
                )}
                suggestion={props.sources.find(
                  (source) => source.id === props.suggestions?.[group.groupId]
                )}
                sources={props.sources}
                error={groupError(
                  group,
                  props.groups,
                  props.sources,
                  props.catalog,
                  t,
                  props.baseline
                )}
                isProbing={props.probing}
                hasUnsavedChanges={props.hasChanges}
                onToggleExpand={() => props.onToggleExpand(group.localId)}
                onChange={props.onUpdateGroup}
                onDelete={() => setDeleteTargetId(group.localId)}
                onProbeGroup={() => props.onProbeGroup(group)}
              />
            ))}
          </div>
        )}
      </ContentSection>

      <ConfirmDialog
        open={deleteTargetId !== null}
        onOpenChange={(open) => {
          if (!open) setDeleteTargetId(null)
        }}
        title={t('Are you sure?')}
        desc={t(
          'This monitored group configuration will be removed from the list.'
        )}
        confirmText={t('Delete')}
        destructive
        handleConfirm={handleConfirmDelete}
      />
    </>
  )
}

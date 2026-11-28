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
  Check,
  ChevronDown,
  ChevronRight,
  Layers,
  Loader2,
  Play,
  Plus,
  Search,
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
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Switch } from '@/components/ui/switch'
import {
  CHANNEL_PLATFORMS,
  isKnownPlatform,
} from '@/features/adty-model-status/lib/channel-status'
import { cn } from '@/lib/utils'

import {
  parseProbeType,
  sortSelectableModels,
  type EditableProbeGroup,
} from './uptime-probe-types'

interface GroupActionButtonsProps {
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
  group: EditableProbeGroup
  displayName: string
  expanded: boolean
  allModels: string[]
  groupModels: string[]
  isProbing: boolean
  hasUnsavedChanges: boolean
  onToggleExpand: () => void
  onChange: (next: EditableProbeGroup) => void
  onDelete: () => void
  onProbeGroup: () => void
}

function ProbeGroupCard(props: ProbeGroupCardProps) {
  const { t } = useTranslation()
  const [modelSearch, setModelSearch] = useState('')
  const [customModelInput, setCustomModelInput] = useState('')

  const groupModelSet = useMemo(
    () => new Set(props.groupModels),
    [props.groupModels]
  )

  const selectableModels = useMemo(
    () =>
      sortSelectableModels(
        props.groupModels,
        props.allModels,
        props.group.probeModel,
        groupModelSet
      ),
    [groupModelSet, props.allModels, props.group.probeModel, props.groupModels]
  )

  const filteredModels = useMemo(() => {
    const query = modelSearch.trim().toLowerCase()
    if (!query) return selectableModels
    return selectableModels.filter((m) => m.toLowerCase().includes(query))
  }, [modelSearch, selectableModels])

  const updateField = <K extends keyof EditableProbeGroup>(
    key: K,
    value: EditableProbeGroup[K]
  ) => {
    props.onChange({ ...props.group, [key]: value })
  }

  const handleApplyCustomModel = () => {
    const trimmed = customModelInput.trim()
    if (!trimmed) return
    updateField('probeModel', trimmed)
    setCustomModelInput('')
  }

  const headerTitle =
    props.group.categoryName.trim() ||
    props.displayName ||
    props.group.groupId ||
    t('Untitled Group')

  const platformLabelKey = props.group.platform
    ? CHANNEL_PLATFORMS.find((p) => p.id === props.group.platform)?.labelKey
    : undefined

  return (
    <Card
      className={cn(
        'overflow-hidden rounded-[14px] py-0 shadow-none transition-opacity',
        !props.group.enabled && 'opacity-75'
      )}
    >
      <div className='flex flex-wrap items-center justify-between gap-2 px-4 py-3'>
        <button
          type='button'
          onClick={props.onToggleExpand}
          aria-expanded={props.expanded}
          className='flex min-w-0 flex-1 flex-wrap items-center gap-2 text-left'
        >
          {props.expanded ? (
            <ChevronDown className='text-muted-foreground size-4 shrink-0' />
          ) : (
            <ChevronRight className='text-muted-foreground size-4 shrink-0' />
          )}
          <span className='truncate text-sm font-semibold'>{headerTitle}</span>
          {props.group.groupId && (
            <Badge variant='outline' className='font-mono text-[11px]'>
              {props.group.groupId}
            </Badge>
          )}
          {platformLabelKey && (
            <Badge variant='secondary' className='text-[11px]'>
              {t(platformLabelKey)}
            </Badge>
          )}
          {props.group.probeType === 'image' && (
            <Badge variant='secondary' className='text-[11px]'>
              {t('Image')}
            </Badge>
          )}
          {props.group.probeModel ? (
            <Badge
              variant='secondary'
              className='max-w-44 truncate font-mono text-[11px]'
              title={props.group.probeModel}
            >
              {props.group.probeModel}
            </Badge>
          ) : (
            <Badge variant='outline' className='text-muted-foreground text-[11px]'>
              {t('No probe model')}
            </Badge>
          )}
          {!props.group.enabled && (
            <Badge variant='outline' className='text-muted-foreground text-[11px]'>
              {t('Disabled')}
            </Badge>
          )}
        </button>

        <div className='flex shrink-0 items-center gap-2'>
          <Switch
            checked={props.group.enabled}
            onCheckedChange={(checked) => updateField('enabled', checked)}
            aria-label={t('Enable probing for {{group}}', {
              group: headerTitle,
            })}
          />
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={props.onProbeGroup}
            disabled={
              props.isProbing || !props.group.groupId || props.hasUnsavedChanges
            }
            title={
              props.hasUnsavedChanges
                ? t('Please save settings before probing')
                : undefined
            }
            className='h-8 gap-1.5 text-xs'
          >
            {props.isProbing ? (
              <Loader2 className='size-3.5 animate-spin' aria-hidden='true' />
            ) : (
              <Play className='size-3.5' aria-hidden='true' />
            )}
            <span className='hidden sm:inline'>{t('Probe Group')}</span>
          </Button>
          <Button
            type='button'
            variant='ghost'
            size='sm'
            onClick={props.onDelete}
            className='text-muted-foreground hover:text-destructive size-8 p-0'
            aria-label={t('Delete')}
          >
            <Trash2 className='size-4' />
          </Button>
        </div>
      </div>

      {props.expanded && (
        <CardContent className='border-border space-y-5 border-t px-4 py-4'>
          <div className='grid gap-4 md:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label htmlFor={`${props.group.localId}-name`} className='text-xs font-medium'>
                {t('Display Name (optional)')}
              </Label>
              <Input
                id={`${props.group.localId}-name`}
                value={props.group.categoryName}
                onChange={(e) => updateField('categoryName', e.target.value)}
                placeholder={props.displayName || props.group.groupId}
                maxLength={50}
              />
            </div>

            <div className='space-y-1.5'>
              <Label htmlFor={`${props.group.localId}-description`} className='text-xs font-medium'>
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
              <Label htmlFor={`${props.group.localId}-platform`} className='text-xs font-medium'>
                {t('Platform')}
              </Label>
              <NativeSelect
                id={`${props.group.localId}-platform`}
                value={props.group.platform}
                onChange={(e) =>
                  updateField(
                    'platform',
                    isKnownPlatform(e.target.value) ? e.target.value : ''
                  )
                }
                className='w-full'
              >
                <NativeSelectOption value=''>{t('Auto')}</NativeSelectOption>
                {CHANNEL_PLATFORMS.map((platform) => (
                  <NativeSelectOption key={platform.id} value={platform.id}>
                    {t(platform.labelKey)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>

            <div className='space-y-1.5'>
              <Label htmlFor={`${props.group.localId}-probe-type`} className='text-xs font-medium'>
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
                <NativeSelectOption value=''>{t('Auto')}</NativeSelectOption>
                <NativeSelectOption value='text'>{t('Text')}</NativeSelectOption>
                <NativeSelectOption value='image'>{t('Image')}</NativeSelectOption>
              </NativeSelect>
            </div>
          </div>

          <div className='space-y-3'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <div>
                <Label className='text-xs font-semibold'>
                  {t('Primary Probe Model')}
                </Label>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Select 1 representative model to probe periodically for this group'
                  )}
                </p>
              </div>
              {props.group.probeModel && (
                <div className='flex items-center gap-1.5'>
                  <Badge variant='secondary' className='gap-1 pr-1 font-mono text-xs'>
                    <span className='max-w-56 truncate' title={props.group.probeModel}>
                      {props.group.probeModel}
                    </span>
                    <button
                      type='button'
                      onClick={() => updateField('probeModel', '')}
                      className='text-muted-foreground hover:text-destructive rounded-xs p-0.5'
                      aria-label={`${t('Clear')} ${props.group.probeModel}`}
                    >
                      <X className='size-3' />
                    </button>
                  </Badge>
                </div>
              )}
            </div>

            <div className='grid gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,18rem)]'>
              <div className='relative'>
                <Search className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2' />
                <Input
                  value={modelSearch}
                  onChange={(e) => setModelSearch(e.target.value)}
                  placeholder={t('Search models...')}
                  className='h-8 pl-8 text-xs'
                />
              </div>
              <div className='flex gap-1.5'>
                <Input
                  value={customModelInput}
                  onChange={(e) => setCustomModelInput(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault()
                      handleApplyCustomModel()
                    }
                  }}
                  placeholder={t('Set custom probe model...')}
                  className='h-8 font-mono text-xs'
                />
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='h-8 shrink-0 px-2.5 text-xs'
                  onClick={handleApplyCustomModel}
                  disabled={!customModelInput.trim()}
                  aria-label={t('Set custom probe model...')}
                >
                  <Check className='size-3.5' />
                </Button>
              </div>
            </div>

            <div className='rounded-lg border'>
              {filteredModels.length === 0 ? (
                <div className='text-muted-foreground py-6 text-center text-xs'>
                  {t('No matching items')}
                </div>
              ) : (
                <ScrollArea className='h-48'>
                  <div
                    role='radiogroup'
                    aria-label={t('Primary Probe Model')}
                    className='flex flex-wrap gap-1.5 p-2.5'
                  >
                    {filteredModels.map((modelName) => {
                      const isSelected = props.group.probeModel === modelName
                      const isInGroup = groupModelSet.has(modelName)
                      return (
                        <button
                          key={modelName}
                          type='button'
                          role='radio'
                          aria-checked={isSelected}
                          onClick={() => updateField('probeModel', modelName)}
                          className={cn(
                            'inline-flex max-w-full items-center gap-1.5 rounded-full border px-2.5 py-1 font-mono text-xs transition-colors',
                            isSelected
                              ? 'border-brand/60 bg-brand-soft text-brand-ink font-medium'
                              : 'border-border bg-card text-foreground hover:bg-muted/60'
                          )}
                          title={modelName}
                        >
                          {isSelected ? (
                            <Check className='size-3 shrink-0' aria-hidden='true' />
                          ) : (
                            <span
                              className={cn(
                                'size-1.5 shrink-0 rounded-full',
                                isInGroup ? 'bg-primary/60' : 'bg-muted-foreground/30'
                              )}
                              aria-hidden='true'
                              title={isInGroup ? t('Enabled in this group') : undefined}
                            />
                          )}
                          <span className='max-w-52 truncate'>{modelName}</span>
                        </button>
                      )
                    })}
                  </div>
                </ScrollArea>
              )}
            </div>
          </div>
        </CardContent>
      )}
    </Card>
  )
}

export interface UptimeProbeGroupsEditorProps {
  groups: EditableProbeGroup[]
  groupDisplayNames: Map<string, string>
  expandedIds: Record<string, boolean>
  allModels: string[]
  modelsByGroup: Record<string, string[]>
  probingAll: boolean
  probingGroupIds: Record<string, boolean>
  hasChanges: boolean
  hasUnaddedGroups: boolean
  onOpenAddGroup: () => void
  onAddAllGroups: () => void
  onToggleExpand: (localId: string) => void
  onUpdateGroup: (next: EditableProbeGroup) => void
  onDeleteGroup: (localId: string) => void
  onProbeGroup: (group: EditableProbeGroup) => void
}

export function UptimeProbeGroupsEditor(props: UptimeProbeGroupsEditorProps) {
  const { t } = useTranslation()
  const [deleteTargetId, setDeleteTargetId] = useState<string | null>(null)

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
          <GroupActionButtons
            primaryVariant='outline'
            hasUnaddedGroups={props.hasUnaddedGroups}
            onOpenAddGroup={props.onOpenAddGroup}
            onAddAllGroups={props.onAddAllGroups}
          />
        }
      >
        {props.groups.length === 0 ? (
          <div className='border-border bg-card rounded-[14px] border'>
            <EmptyState
              title={t('No monitored groups configured')}
              description={t(
                'Click "Add Group" to select system groups and a primary probe model for built-in channel health probing.'
              )}
              action={
                <div className='flex flex-wrap items-center justify-center gap-2'>
                  <GroupActionButtons
                    primaryVariant='brand'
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
                displayName={
                  (group.groupId
                    ? props.groupDisplayNames.get(group.groupId)
                    : undefined) ?? group.groupId
                }
                expanded={Boolean(props.expandedIds[group.localId])}
                allModels={props.allModels}
                groupModels={
                  group.groupId ? (props.modelsByGroup[group.groupId] ?? []) : []
                }
                isProbing={
                  Boolean(props.probingGroupIds[group.localId]) ||
                  props.probingAll
                }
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

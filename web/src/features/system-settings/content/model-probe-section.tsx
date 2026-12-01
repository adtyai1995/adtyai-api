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
import { useQueryClient } from '@tanstack/react-query'
import { Check, Plus, Search } from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { ScrollArea } from '@/components/ui/scroll-area'
import {
  adminGroupsQueryKey,
  getAdminGroups,
  type AdminGroup,
} from '@/features/groups/api'
import {
  triggerModelProbe,
  MODEL_PROBE_STATUS_QUERY_KEY,
  type ModelProbeResponseData,
} from '@/features/model-status/api'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import {
  pickContentText,
  toContentLang,
  type ContentLang,
} from '@/lib/adty-lang'
import { compareGroupNames } from '@/lib/group-name-order'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  useBatchUpdateOptions,
  useUpdateOption,
} from '../hooks/use-update-option'
import { ModelProbeConfigCard } from './model-probe-config-card'
import { ModelProbeGroupsEditor } from './model-probe-groups-editor'
import {
  buildEditableGroupFromAdmin,
  buildModelProbeOptionEntries,
  fetchAvailableProbeModels,
  formatImageIntervalInput,
  formatIntervalInput,
  formatTimeoutInput,
  MAX_GROUPS,
  parseGroups,
  summarizeProbeResult,
  MODEL_PROBE_OPTION_KEYS,
  validateProbeSettings,
  type EditableProbeGroup,
  type ModelProbeSectionProps,
} from './model-probe-types'

interface AddProbeGroupDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  groupSearch: string
  onGroupSearchChange: (value: string) => void
  isLoading: boolean
  availableAdminGroups: AdminGroup[]
  hasUnaddedGroups: boolean
  modelsByGroup: Record<string, string[]>
  contentLang: ContentLang
  onSelectAdminGroup: (adminGroup: AdminGroup) => void
  onAddAllGroups: () => void
}

function AddProbeGroupDialog(props: AddProbeGroupDialogProps) {
  const { t } = useTranslation()

  let groupDialogBody: ReactNode
  if (props.isLoading) {
    groupDialogBody = <LoadingState message={t('Loading groups...')} />
  } else if (props.availableAdminGroups.length === 0) {
    groupDialogBody = (
      <EmptyState
        title={t('All system groups have been added or no groups match')}
        className='rounded-lg border py-8'
      />
    )
  } else {
    groupDialogBody = (
      <ScrollArea className='max-h-72'>
        <div className='space-y-1.5 pr-2'>
          {props.availableAdminGroups.map((adminGroup) => {
            const displayName =
              pickContentText(adminGroup.names, props.contentLang) || '—'
            const desc = pickContentText(adminGroup.descs, props.contentLang)
            const modelCount = (props.modelsByGroup[adminGroup.id] ?? []).length
            return (
              <button
                key={adminGroup.id}
                type='button'
                onClick={() => props.onSelectAdminGroup(adminGroup)}
                className='hover:bg-muted/60 border-border flex w-full items-center justify-between gap-3 rounded-lg border px-3 py-2.5 text-left transition-colors'
              >
                <div className='min-w-0 flex-1'>
                  <div className='flex items-center gap-2'>
                    <span className='truncate text-sm font-medium'>
                      {displayName}
                    </span>
                  </div>
                  {desc && (
                    <p className='text-muted-foreground mt-0.5 truncate text-xs'>
                      {desc}
                    </p>
                  )}
                </div>
                <div className='flex shrink-0 items-center gap-2'>
                  <Badge variant='secondary' className='text-[11px]'>
                    {t('{{count}} models', { count: modelCount })}
                  </Badge>
                  <Badge variant='outline' className='text-[11px]'>
                    {t('{{count}} channels', {
                      count: adminGroup.refs.channels,
                    })}
                  </Badge>
                  <Check className='text-muted-foreground size-4 opacity-50' />
                </div>
              </button>
            )
          })}
        </div>
      </ScrollArea>
    )
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Select Group')}
      description={t(
        'Choose a system group to enable built-in channel health probing'
      )}
      contentHeight='auto'
      bodyClassName='space-y-3'
    >
      <div className='flex flex-wrap items-center gap-2'>
        <div className='relative min-w-0 flex-1'>
          <Search className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2' />
          <Input
            value={props.groupSearch}
            onChange={(e) => props.onGroupSearchChange(e.target.value)}
            placeholder={t('Search system groups...')}
            className='pl-8'
          />
        </div>
        {props.hasUnaddedGroups && (
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={props.onAddAllGroups}
            className='shrink-0'
          >
            <Plus className='size-4' />
            {t('Add all groups')}
          </Button>
        )}
      </div>

      {groupDialogBody}
    </Dialog>
  )
}

export function ModelProbeSection(props: ModelProbeSectionProps) {
  const { t, i18n } = useTranslation()
  const contentLang = toContentLang(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const updateOption = useUpdateOption()
  const { updateBatch, isPending: saving } = useBatchUpdateOptions()

  const [isEnabled, setIsEnabled] = useState(props.enabled)
  const [intervalInput, setIntervalInput] = useState(() =>
    formatIntervalInput(props.intervalMinutes)
  )
  const [imageIntervalInput, setImageIntervalInput] = useState(() =>
    formatImageIntervalInput(props.imageIntervalMinutes)
  )
  const [timeoutInput, setTimeoutInput] = useState(() =>
    formatTimeoutInput(props.timeoutSeconds)
  )
  const [groups, setGroups] = useState<EditableProbeGroup[]>(() =>
    parseGroups(props.data)
  )
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({})
  const [intervalDirty, setIntervalDirty] = useState(false)
  const [imageIntervalDirty, setImageIntervalDirty] = useState(false)
  const [timeoutDirty, setTimeoutDirty] = useState(false)
  const [groupsDirty, setGroupsDirty] = useState(false)
  const dirtyFlagsRef = useRef({
    interval: false,
    imageInterval: false,
    timeout: false,
    groups: false,
  })
  dirtyFlagsRef.current = {
    interval: intervalDirty,
    imageInterval: imageIntervalDirty,
    timeout: timeoutDirty,
    groups: groupsDirty,
  }
  const [probingAll, setProbingAll] = useState(false)
  const [probingGroupIds, setProbingGroupIds] = useState<
    Record<string, boolean>
  >({})

  const [showAddGroupDialog, setShowAddGroupDialog] = useState(false)
  const [groupSearch, setGroupSearch] = useState('')

  useEffect(() => {
    setIsEnabled(props.enabled)
  }, [props.enabled])

  useEffect(() => {
    if (dirtyFlagsRef.current.interval) return
    setIntervalInput(formatIntervalInput(props.intervalMinutes))
  }, [props.intervalMinutes])

  useEffect(() => {
    if (dirtyFlagsRef.current.imageInterval) return
    setImageIntervalInput(formatImageIntervalInput(props.imageIntervalMinutes))
  }, [props.imageIntervalMinutes])

  useEffect(() => {
    if (dirtyFlagsRef.current.timeout) return
    setTimeoutInput(formatTimeoutInput(props.timeoutSeconds))
  }, [props.timeoutSeconds])

  useEffect(() => {
    if (dirtyFlagsRef.current.groups) return
    const parsed = parseGroups(props.data)
    setGroups(parsed)
    setExpandedIds((prev) => {
      if (Object.keys(prev).length > 0) return prev
      const initial: Record<string, boolean> = {}
      if (parsed[0]) initial[parsed[0].localId] = true
      return initial
    })
  }, [props.data])

  const adminGroupsQuery = useAuthQuery({
    queryKey: adminGroupsQueryKey,
    queryFn: getAdminGroups,
    staleTime: 60 * 1000,
  })

  const systemModelsQuery = useAuthQuery({
    queryKey: ['model-probe', 'available-models'],
    queryFn: fetchAvailableProbeModels,
    staleTime: 60 * 1000,
  })

  const groupDisplayNames = useMemo(() => {
    const map = new Map<string, string>()
    for (const item of adminGroupsQuery.data ?? []) {
      const name = pickContentText(item.names, contentLang)
      map.set(item.id, name)
    }
    return map
  }, [adminGroupsQuery.data, contentLang])

  const sortedProbeGroups = useMemo(() => {
    return [...groups].sort((a, b) =>
      compareGroupNames(
        a.categoryName.trim() || groupDisplayNames.get(a.groupId),
        b.categoryName.trim() || groupDisplayNames.get(b.groupId)
      )
    )
  }, [groupDisplayNames, groups])

  const addedGroupIds = useMemo(
    () => new Set(groups.map((g) => g.groupId).filter(Boolean)),
    [groups]
  )

  const unaddedAdminGroups = useMemo(
    () =>
      (adminGroupsQuery.data ?? [])
        .filter((g) => !addedGroupIds.has(g.id))
        .sort((a, b) =>
          compareGroupNames(
            groupDisplayNames.get(a.id),
            groupDisplayNames.get(b.id)
          )
        ),
    [addedGroupIds, adminGroupsQuery.data, groupDisplayNames]
  )

  const availableAdminGroups = useMemo(() => {
    const query = groupSearch.trim().toLowerCase()
    if (!query) return unaddedAdminGroups
    return unaddedAdminGroups.filter((g) => {
      const displayName = pickContentText(g.names, contentLang).toLowerCase()
      return g.id.toLowerCase().includes(query) || displayName.includes(query)
    })
  }, [contentLang, groupSearch, unaddedAdminGroups])

  const hasChanges =
    intervalDirty || imageIntervalDirty || timeoutDirty || groupsDirty
  useDraftNavigation(hasChanges)

  const handleToggleEnabled = async (checked: boolean) => {
    try {
      await updateOption.mutateAsync({
        key: MODEL_PROBE_OPTION_KEYS.enabled,
        value: checked,
      })
      setIsEnabled(checked)
      void queryClient.invalidateQueries({
        queryKey: MODEL_PROBE_STATUS_QUERY_KEY,
      })
    } catch {
      // Handled by useUpdateOption onError.
    }
  }

  const handleOpenAddGroup = () => {
    if (groups.length >= MAX_GROUPS) {
      toast.error(
        t('Monitored groups cannot exceed {{count}} entries', {
          count: MAX_GROUPS,
        })
      )
      return
    }
    setGroupSearch('')
    setShowAddGroupDialog(true)
    void adminGroupsQuery.refetch()
    void systemModelsQuery.refetch()
  }

  const handleSelectAdminGroup = (adminGroup: AdminGroup) => {
    const groupModels = systemModelsQuery.data?.[adminGroup.id] ?? []
    const newGroup = buildEditableGroupFromAdmin(
      adminGroup,
      contentLang,
      groupModels
    )
    setGroups((prev) => [...prev, newGroup])
    setExpandedIds((prev) => ({ ...prev, [newGroup.localId]: true }))
    setGroupsDirty(true)
    setShowAddGroupDialog(false)
  }

  const handleAddAllGroups = () => {
    if (unaddedAdminGroups.length === 0) return
    const remainingSlots = Math.max(0, MAX_GROUPS - groups.length)
    if (remainingSlots === 0) {
      toast.error(
        t('Monitored groups cannot exceed {{count}} entries', {
          count: MAX_GROUPS,
        })
      )
      return
    }
    const batch = unaddedAdminGroups
      .slice(0, remainingSlots)
      .map((adminGroup, idx) =>
        buildEditableGroupFromAdmin(
          adminGroup,
          contentLang,
          systemModelsQuery.data?.[adminGroup.id] ?? [],
          idx
        )
      )
    setGroups((prev) => [...prev, ...batch])
    if (batch[0]) {
      setExpandedIds((prev) => ({ ...prev, [batch[0].localId]: true }))
    }
    setGroupsDirty(true)
    setShowAddGroupDialog(false)
    toast.success(
      t('Added {{count}} groups. Click Save Settings to apply.', {
        count: batch.length,
      })
    )
  }

  const handleUpdateGroup = (next: EditableProbeGroup) => {
    setGroups((prev) =>
      prev.map((item) => (item.localId === next.localId ? next : item))
    )
    setGroupsDirty(true)
  }

  const handleDeleteGroup = (localId: string) => {
    setGroups((prev) => prev.filter((item) => item.localId !== localId))
    setGroupsDirty(true)
  }

  const showProbeSummaryToast = (data: ModelProbeResponseData | undefined) => {
    const summary = summarizeProbeResult(data)
    if (summary.hasCounts) {
      toast.success(
        t('Probe finished: {{probed}} checked, {{up}} up, {{down}} down', {
          probed: summary.probed,
          up: summary.up,
          down: summary.down,
        })
      )
      return
    }
    toast.success(t('Model connectivity probe completed'))
  }

  const handleProbeNow = async () => {
    if (hasChanges) return
    setProbingAll(true)
    try {
      const res = requireServerSuccess(await triggerModelProbe())
      showProbeSummaryToast(res.data)
      void queryClient.invalidateQueries({
        queryKey: MODEL_PROBE_STATUS_QUERY_KEY,
      })
    } catch (error) {
      handleServerError(error, t('Failed to run connectivity probe'))
    } finally {
      setProbingAll(false)
    }
  }

  const handleProbeGroup = async (group: EditableProbeGroup) => {
    if (hasChanges) return
    const groupId = group.groupId.trim()
    if (!groupId) return
    setProbingGroupIds((prev) => ({ ...prev, [group.localId]: true }))
    try {
      const res = requireServerSuccess(
        await triggerModelProbe({ group_id: groupId })
      )
      showProbeSummaryToast(res.data)
      void queryClient.invalidateQueries({
        queryKey: MODEL_PROBE_STATUS_QUERY_KEY,
      })
    } catch (error) {
      handleServerError(error, t('Failed to run connectivity probe'))
    } finally {
      setProbingGroupIds((prev) => ({ ...prev, [group.localId]: false }))
    }
  }

  const handleSaveAll = async () => {
    if (groupsDirty && systemModelsQuery.data) {
      const stale = groups.find((group) => {
        const groupKey = group.groupId || group.categoryName.trim()
        return (
          group.probeModel &&
          !systemModelsQuery.data?.[groupKey]?.includes(group.probeModel)
        )
      })
      if (stale) {
        toast.error(
          t(
            'The selected model is no longer supported by this group. Select another model to resume probing.'
          )
        )
        setExpandedIds((current) => ({ ...current, [stale.localId]: true }))
        return
      }
    }
    const {
      error: validationError,
      interval,
      imageInterval,
      timeout,
    } = validateProbeSettings({
      intervalInput,
      imageIntervalInput,
      timeoutInput,
      groups,
      t,
    })
    if (validationError) {
      toast.error(validationError)
      return
    }
    const entries = buildModelProbeOptionEntries({
      intervalDirty,
      imageIntervalDirty,
      timeoutDirty,
      groupsDirty,
      interval,
      imageInterval,
      timeout,
      groups,
      groupDisplayNames,
    })
    const { savedKeys } = await updateBatch(entries, {
      notifyNoChanges: true,
      errorMessage: t('Failed to save model probe settings'),
      onItemSaved: (entry) => {
        if (entry.key === MODEL_PROBE_OPTION_KEYS.intervalMinutes) {
          setIntervalDirty(false)
        } else if (entry.key === MODEL_PROBE_OPTION_KEYS.imageIntervalMinutes) {
          setImageIntervalDirty(false)
        } else if (entry.key === MODEL_PROBE_OPTION_KEYS.timeoutSeconds) {
          setTimeoutDirty(false)
        } else if (entry.key === MODEL_PROBE_OPTION_KEYS.groups) {
          setGroupsDirty(false)
        }
      },
    })
    if (savedKeys.length > 0) {
      void queryClient.invalidateQueries({
        queryKey: MODEL_PROBE_STATUS_QUERY_KEY,
      })
    }
  }

  const modelsByGroup = systemModelsQuery.data ?? {}

  return (
    <div className='flex min-w-0 flex-col gap-8'>
      <ModelProbeConfigCard
        isEnabled={isEnabled}
        onToggleEnabled={(checked) => void handleToggleEnabled(checked)}
        intervalInput={intervalInput}
        onIntervalChange={(value) => {
          setIntervalInput(value)
          setIntervalDirty(true)
        }}
        imageIntervalInput={imageIntervalInput}
        onImageIntervalChange={(value) => {
          setImageIntervalInput(value)
          setImageIntervalDirty(true)
        }}
        timeoutInput={timeoutInput}
        onTimeoutChange={(value) => {
          setTimeoutInput(value)
          setTimeoutDirty(true)
        }}
        hasChanges={hasChanges}
        saving={saving}
        isUpdatingToggle={updateOption.isPending}
        probingAll={probingAll}
        onSaveAll={() => void handleSaveAll()}
        onProbeNow={() => void handleProbeNow()}
      />

      <ModelProbeGroupsEditor
        groups={sortedProbeGroups}
        groupDisplayNames={groupDisplayNames}
        expandedIds={expandedIds}
        modelsLoaded={systemModelsQuery.isSuccess}
        modelsByGroup={modelsByGroup}
        probingAll={probingAll}
        probingGroupIds={probingGroupIds}
        hasChanges={hasChanges}
        hasUnaddedGroups={unaddedAdminGroups.length > 0}
        onOpenAddGroup={handleOpenAddGroup}
        onAddAllGroups={handleAddAllGroups}
        onToggleExpand={(localId) =>
          setExpandedIds((prev) => ({
            ...prev,
            [localId]: !prev[localId],
          }))
        }
        onUpdateGroup={handleUpdateGroup}
        onDeleteGroup={handleDeleteGroup}
        onProbeGroup={(group) => void handleProbeGroup(group)}
      />

      <AddProbeGroupDialog
        open={showAddGroupDialog}
        onOpenChange={setShowAddGroupDialog}
        groupSearch={groupSearch}
        onGroupSearchChange={setGroupSearch}
        isLoading={adminGroupsQuery.isLoading}
        availableAdminGroups={availableAdminGroups}
        hasUnaddedGroups={unaddedAdminGroups.length > 0}
        modelsByGroup={modelsByGroup}
        contentLang={contentLang}
        onSelectAdminGroup={handleSelectAdminGroup}
        onAddAllGroups={handleAddAllGroups}
      />
    </div>
  )
}

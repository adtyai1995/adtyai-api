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
import { useIsMutating } from '@tanstack/react-query'
import { Check, Plus, Search } from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { ScrollArea } from '@/components/ui/scroll-area'
import {
  adminGroupsQueryKey,
  getAdminGroups,
  type AdminGroup,
} from '@/features/groups/api'
import type {
  ModelProbeRequest,
  ProbeTargetResult,
} from '@/features/model-status/api'
import {
  officialReading,
  useMonitorDeadlines,
  type Expiry,
} from '@/features/model-status/hooks/use-monitor-deadlines'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import {
  pickContentText,
  toContentLang,
  type ContentLang,
} from '@/lib/adty-lang'
import { compareGroupNames } from '@/lib/group-name-order'
import { createIdempotencyKey } from '@/lib/idempotency'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsPageFormActions } from '../components/settings-page-context'
import { useMonitorOptions } from '../hooks/use-monitor-options'
import { usePaidProbe, type ProbeConfirmation } from '../hooks/use-paid-probe'
import { getOptionValue } from '../hooks/use-system-options'
import { ModelProbeConfigCard } from './model-probe-config-card'
import { monitorDefaults } from './model-probe-defaults'
import { ModelProbeGroupsEditor } from './model-probe-groups-editor'
import {
  monitorSchema,
  monitorKey,
  fetchMonitorOptions,
  type MonitorSnapshot,
  monitorUpdates,
  monitorValues,
  type MonitorValues,
} from './model-probe-options'
import { SourceList } from './model-probe-source-list'
import {
  fetchSources,
  withDiagnostics,
  canBindSource,
  fetchStatistics,
  sourceConfig,
  sourcesKey,
  statisticsKey,
  type OfficialSource,
  type SourceData,
} from './model-probe-sources'
import {
  buildEditableGroupFromAdmin,
  groupError,
  serializeGroups,
  fetchAvailableProbeModels,
  MAX_GROUPS,
  parseGroups,
  rebaseSourceBindings,
  type EditableProbeGroup,
} from './model-probe-types'

interface AddProbeGroupDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  groupSearch: string
  onGroupSearchChange: (value: string) => void
  isLoading: boolean
  modelsReady: boolean
  onRetry: () => void
  failed: boolean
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
  if (props.failed) {
    groupDialogBody = (
      <ErrorState
        title={t('Failed to load group models')}
        onRetry={props.onRetry}
      />
    )
  } else if (props.isLoading) {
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
              <Button
                variant='outline'
                key={adminGroup.id}
                type='button'
                disabled={!props.modelsReady || modelCount === 0}
                onClick={() => props.onSelectAdminGroup(adminGroup)}
                className='hover:bg-muted/60 border-border flex h-auto w-full items-center justify-between gap-3 rounded-lg border px-3 py-2.5 text-left transition-colors'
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
              </Button>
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
        'Choose a group. Check the suggested official service before saving.'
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
            aria-label={t('Search system groups...')}
            placeholder={t('Search system groups...')}
            className='pl-8'
          />
        </div>
        {props.hasUnaddedGroups && (
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={!props.modelsReady}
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

const emptyDiagnostics: SourceData = {
  sources: [],
  groups: [],
  allowedHosts: [],
}

export function ModelProbeSection() {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const { t } = useTranslation()
  const [generation, setGeneration] = useState(0)
  const options = useAuthQuery({
    queryKey: monitorKey,
    queryFn: fetchMonitorOptions,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  })
  const sources = useAuthQuery({
    queryKey: sourcesKey,
    queryFn: fetchSources,
    retry: false,
  })
  if (!options.data) {
    if (options.isError) {
      return (
        <ErrorState
          title={t('Failed to load settings')}
          onRetry={() => {
            void sources.refetch()
            void options.refetch()
          }}
        />
      )
    }
    return <LoadingState message={t('Loading monitoring settings...')} />
  }
  return (
    <MonitorEditor
      key={`${userId}-${generation}`}
      diagnosticsAt={sources.dataUpdatedAt}
      retryDiagnostics={() => void sources.refetch()}
      diagnosticsPending={sources.isPending || sources.fetchStatus !== 'idle'}
      diagnosticsFailed={sources.isError}
      initial={options.data}
      diagnostics={sources.isError ? undefined : sources.data}
      refreshing={options.isFetching}
      onReload={async () => {
        const result = await options.refetch()
        if (result.isSuccess) {
          setGeneration((prev) => prev + 1)
          void sources.refetch()
        }
      }}
    />
  )
}

function MonitorEditor(props: {
  initial: MonitorSnapshot
  diagnostics?: SourceData
  diagnosticsAt: number
  diagnosticsPending: boolean
  diagnosticsFailed: boolean
  retryDiagnostics: () => void
  refreshing: boolean
  onReload: () => Promise<void>
}) {
  const { t, i18n } = useTranslation()
  const contentLang = toContentLang(i18n.resolvedLanguage || i18n.language)
  const { save, snapshot, conflict, handleConflict, requireReload, saving } =
    useMonitorOptions(props.initial)
  const saved = useMemo(
    () =>
      monitorValues(
        getOptionValue(
          Object.entries(snapshot.values).map(([key, value]) => ({
            key,
            value,
          })),
          monitorDefaults
        )
      ),
    [snapshot.values]
  )
  const readSource = useMemo(
    () => (source: OfficialSource, expired: Expiry) => {
      const until =
        source.validUntil ??
        (source.lastCheckedAt
          ? source.lastCheckedAt + saved.status_stale_minutes * 60
          : undefined)
      const status = source.lastError
        ? 'unknown'
        : officialReading(source.status, until, source.officialImpacts, expired)
      return { ...source, status }
    },
    [saved.status_stale_minutes]
  )
  const readings = useMonitorDeadlines(
    props.diagnostics?.sources,
    props.diagnosticsAt,
    readSource
  )
  const data = useMemo(
    () =>
      withDiagnostics(snapshot.sources, {
        ...(props.diagnostics ?? emptyDiagnostics),
        sources: readings,
      }),
    [snapshot.sources, props.diagnostics, readings]
  )
  const form = useForm<MonitorValues>({
    resolver: zodResolver(monitorSchema),
    defaultValues: saved,
  })
  const [officialEnabled, trafficEnabled] = useWatch({
    control: form.control,
    name: ['official_status_enabled', 'traffic_enabled'],
  })
  // A refetch keeps the previous catalog visible, even after a source edit.
  const waitingForSources = officialEnabled && props.diagnosticsPending
  const baseline = useMemo(
    () => parseGroups(snapshot.groups),
    [snapshot.groups]
  )
  const [draft, setDraft] = useState<EditableProbeGroup[]>()
  const groups = draft ?? baseline
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({})
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [showAddGroupDialog, setShowAddGroupDialog] = useState(false)
  const [groupSearch, setGroupSearch] = useState('')
  const [confirmation, setConfirmation] = useState<
    { save: MonitorValues } | ProbeConfirmation
  >()
  const statistics = useAuthQuery({
    queryKey: statisticsKey,
    queryFn: fetchStatistics,
    refetchOnMount: 'always',
    retry: false,
  })
  const syncing = useIsMutating({ mutationKey: sourcesKey }) > 0
  const probe = usePaidProbe(handleConflict)
  const busy =
    saving || syncing || probe.isPending || props.refreshing || conflict
  const hasChanges =
    !!draft || Object.keys(form.formState.dirtyFields).length > 0
  useDraftNavigation(hasChanges)

  const adminGroupsQuery = useAuthQuery({
    queryKey: adminGroupsQueryKey,
    queryFn: getAdminGroups,
    staleTime: 60 * 1000,
  })

  const systemModelsQuery = useAuthQuery({
    queryKey: ['model-probe', 'available-models'],
    queryFn: fetchAvailableProbeModels,
    retry: false,
    meta: { errorToast: false },
    // A conflict reload can switch the saved target and its assigned models.
    refetchOnMount: 'always',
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

  // Never reuse a previous catalog while refreshing or after a failed reload.
  const catalog =
    systemModelsQuery.isSuccess && systemModelsQuery.fetchStatus === 'idle'
      ? systemModelsQuery.data
      : undefined
  const modelsReady =
    !!catalog && adminGroupsQuery.isSuccess && !adminGroupsQuery.isFetching
  const readyToAdd = modelsReady && !waitingForSources
  const assigned = unaddedAdminGroups.filter(
    (group) => catalog?.assigned[group.id]?.length
  )
  function suggestedBinding(id: string) {
    if (!officialEnabled) return
    const suggestion = data.suggestions?.[id]
    if (
      !suggestion ||
      suggestion === 'vertex-gemini' ||
      suggestion === 'azure-openai'
    ) {
      return
    }
    const source = data.sources.find((item) => item.id === suggestion)
    if (source && !source.requiresRegion && canBindSource(source)) {
      return suggestion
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
    const groupModels = catalog?.assigned[adminGroup.id] ?? []
    if (!readyToAdd || !groupModels.length) return
    const newGroup = buildEditableGroupFromAdmin(
      adminGroup,
      contentLang,
      0,
      suggestedBinding(adminGroup.id)
    )
    setDraft([...groups, newGroup])
    setShowAddGroupDialog(false)
  }

  const handleAddAllGroups = () => {
    if (!readyToAdd || assigned.length === 0) return
    const remainingSlots = Math.max(0, MAX_GROUPS - groups.length)
    if (remainingSlots === 0) {
      toast.error(
        t('Monitored groups cannot exceed {{count}} entries', {
          count: MAX_GROUPS,
        })
      )
      return
    }
    const batch = assigned
      .slice(0, remainingSlots)
      .map((adminGroup, idx) =>
        buildEditableGroupFromAdmin(
          adminGroup,
          contentLang,
          idx,
          suggestedBinding(adminGroup.id)
        )
      )
    setDraft([...groups, ...batch])
    setShowAddGroupDialog(false)
    toast.success(
      t('Added {{count}} groups. Click Save Settings to apply.', {
        count: batch.length,
      })
    )
  }

  const enabled = saved.uptime_kuma_enabled && saved.active_probe_enabled
  const canProbe = !probe.receipt && enabled && !!snapshot.version && !!catalog
  const activeGroups = groups.filter(
    (group) => group.enabled && group.monitorMode === 'active'
  )
  const activeTargetsReady = activeGroups.every((group) =>
    catalog?.active[group.groupId]?.includes(group.probeModel)
  )
  const allTargetsReady = activeGroups.length > 0 && activeTargetsReady
  function confirmProbe(probe: ModelProbeRequest) {
    setConfirmation({ probe, idempotencyKey: createIdempotencyKey() })
  }
  function confirmGroupProbe(group: EditableProbeGroup) {
    const target = activeGroups.find((item) => item.localId === group.localId)
    if (
      !canProbe ||
      hasChanges ||
      !target?.groupId ||
      !catalog.active[target.groupId]?.includes(target.probeModel)
    ) {
      return
    }
    confirmProbe({
      expected_version: snapshot.version,
      group_id: target.groupId,
      model: target.probeModel,
    })
  }
  let confirmationText = t(
    'Scheduled probes send real model requests and may incur charges, including image generation. Save these settings?'
  )
  let confirmationDisabled = busy || !activeTargetsReady
  if (confirmation && 'probe' in confirmation) {
    const request = confirmation.probe
    const ready = request.all
      ? allTargetsReady
      : catalog?.active[request.group_id]?.includes(request.model)
    confirmationDisabled = busy || hasChanges || !canProbe || !ready
    confirmationText = request.all
      ? t(
          'Probe all enabled active groups now? Each request may incur charges.'
        )
      : t(
          'Probe {{model}} in group {{group}} only? This request may incur charges.',
          {
            model: request.model,
            group: request.group_id,
          }
        )
  }
  const referenced = new Set(
    [...baseline, ...groups].map((group) => group.sourceId).filter(Boolean)
  )

  async function saveSources(sources: OfficialSource[]) {
    const next = await save({
      'console_setting.official_status_sources': JSON.stringify(
        sources.map(sourceConfig)
      ),
    })
    if (!next) return false
    if (draft) {
      const merged = rebaseSourceBindings(
        baseline,
        draft,
        parseGroups(next.groups),
        next.sources
      )
      if (merged) setDraft(merged)
      else requireReload()
    }
    return true
  }

  async function saveSettings(values: MonitorValues) {
    const payload = draft && serializeGroups(draft, groupDisplayNames)
    if (await save(monitorUpdates(values, saved, JSON.stringify(payload)))) {
      form.reset(values)
      setDraft(undefined)
    }
  }

  const submit = form.handleSubmit(
    async (values) => {
      if (busy || !hasChanges) return
      // Activation and cadence changes revalidate saved targets too. A switch-only
      // stop must remain available even if a model disappeared or loading failed.
      const enablingPaid =
        values.active_probe_enabled && !saved.active_probe_enabled
      const paidIntervalChanged =
        values.model_probe_interval_minutes !==
          saved.model_probe_interval_minutes ||
        values.image_probe_interval_minutes !==
          saved.image_probe_interval_minutes
      const checkTargets =
        !!draft ||
        enablingPaid ||
        paidIntervalChanged ||
        (values.uptime_kuma_enabled && !saved.uptime_kuma_enabled) ||
        (values.traffic_enabled && !saved.traffic_enabled) ||
        (values.official_status_enabled && !saved.official_status_enabled) ||
        values.official_status_interval_minutes !==
          saved.official_status_interval_minutes
      if (checkTargets) {
        if (groups.length > MAX_GROUPS) {
          toast.error(
            t('Monitored groups cannot exceed {{count}} entries', {
              count: MAX_GROUPS,
            })
          )
          return
        }
        for (const group of sortedProbeGroups) {
          if (!catalog && group.enabled && group.probeModel) {
            const previous = baseline.find(
              (item) => item.localId === group.localId
            )
            if (
              group.monitorMode === 'active' ||
              !previous?.enabled ||
              previous.probeModel !== group.probeModel
            ) {
              toast.error(
                systemModelsQuery.isError
                  ? t('Failed to load group models')
                  : t('Loading...')
              )
              return
            }
          }
          const error = groupError(
            group,
            sortedProbeGroups,
            data.sources,
            catalog,
            t,
            baseline
          )
          if (error) {
            if (group.probeModel) {
              setExpandedIds((prev) => ({ ...prev, [group.localId]: true }))
            } else {
              document
                .querySelector<HTMLInputElement>(
                  `#${CSS.escape(group.localId)}-probe-model`
                )
                ?.focus()
            }
            toast.error(error)
            return
          }
        }
      }
      const willRun =
        values.uptime_kuma_enabled &&
        values.active_probe_enabled &&
        activeGroups.length > 0
      if (
        enablingPaid ||
        (willRun && (!enabled || !!draft || paidIntervalChanged))
      ) {
        setConfirmation({ save: values })
        return
      }
      await saveSettings(values)
    },
    (errors) => {
      if (
        Object.keys(errors).some(
          (field) =>
            field !== 'official_status_interval_minutes' &&
            field !== 'status_stale_minutes'
        )
      ) {
        setAdvancedOpen(true)
      }
    }
  )

  return (
    <>
      {conflict && (
        <MonitorConflict busy={props.refreshing} onReload={props.onReload} />
      )}
      <SettingsPageFormActions
        onSave={() => void submit()}
        saveLabel='Save Settings'
        onReset={() => {
          form.reset(saved)
          setDraft(undefined)
        }}
        isResetDisabled={!hasChanges || busy}
        isSaveDisabled={!hasChanges || busy}
        isSaving={saving}
      />
      {probe.receipt?.results && (
        <PartialProbeReport
          results={probe.receipt.results}
          onReviewed={probe.reviewed}
        />
      )}
      {probe.receipt && !probe.receipt.results && !probe.isPending && (
        <Alert>
          <AlertTitle>{t('Paid probe result unknown')}</AlertTitle>
          <AlertDescription className='flex min-w-0 flex-col gap-2'>
            <span className='text-foreground font-mono wrap-anywhere'>
              {probe.receipt.probe.all
                ? t('All enabled active groups at confirmation')
                : `${probe.receipt.probe.group_id} / ${probe.receipt.probe.model}`}
            </span>
            <span>
              {t(
                'Retry with the original confirmation to retrieve the result. If the first request never arrived, this may start a paid probe.'
              )}
            </span>
            <div className='flex flex-wrap gap-2'>
              <Button size='sm' disabled={busy} onClick={probe.retry}>
                {t('Retry original request')}
              </Button>
              <Button size='sm' variant='outline' onClick={probe.reviewed}>
                {t('I have verified delivery separately')}
              </Button>
            </div>
          </AlertDescription>
        </Alert>
      )}
      <fieldset disabled={busy} className='flex min-w-0 flex-col gap-4'>
        <ModelProbeConfigCard
          form={form}
          advancedOpen={advancedOpen}
          onAdvancedChange={setAdvancedOpen}
          busy={busy}
          probing={probe.isPending}
          canProbe={canProbe && allTargetsReady}
          hasChanges={hasChanges}
          onProbeNow={() =>
            confirmProbe({ expected_version: snapshot.version, all: true })
          }
        />
        {props.diagnosticsFailed && (
          <ErrorState
            className='min-h-0'
            title={t('Failed to load monitoring sources')}
            onRetry={props.retryDiagnostics}
          />
        )}
        {systemModelsQuery.isError && !showAddGroupDialog && (
          <ErrorState
            className='min-h-0'
            title={t('Failed to load group models')}
            onRetry={() => void systemModelsQuery.refetch()}
          />
        )}
        {statistics.isError && (
          <ErrorState
            className='min-h-0'
            title={t('Traffic statistics unavailable')}
            onRetry={() => void statistics.refetch()}
          />
        )}
        <ModelProbeGroupsEditor
          groups={sortedProbeGroups}
          sources={data.sources}
          statistics={
            statistics.isSuccess && !statistics.isFetching
              ? statistics.data
              : []
          }
          baseline={baseline}
          suggestions={officialEnabled ? data.suggestions : undefined}
          modelsReady={readyToAdd}
          waitingForSources={waitingForSources}
          officialEnabled={officialEnabled}
          trafficEnabled={trafficEnabled}
          activeEnabled={enabled}
          groupDisplayNames={groupDisplayNames}
          expandedIds={expandedIds}
          catalog={catalog}
          probing={probe.isPending}
          canProbe={canProbe}
          hasChanges={hasChanges}
          hasUnaddedGroups={
            unaddedAdminGroups.length > 0 &&
            (!modelsReady || assigned.length > 0)
          }
          onOpenAddGroup={handleOpenAddGroup}
          onAddAllGroups={handleAddAllGroups}
          onToggleExpand={(localId) =>
            setExpandedIds((prev) => ({ ...prev, [localId]: !prev[localId] }))
          }
          onUpdateGroup={(next) =>
            setDraft(
              groups.map((item) =>
                item.localId === next.localId ? next : item
              )
            )
          }
          onDeleteGroup={(id) =>
            setDraft(groups.filter((item) => item.localId !== id))
          }
          onProbeGroup={confirmGroupProbe}
        />
        <SourceList
          data={data}
          conflict={
            conflict ? (
              <MonitorConflict
                busy={props.refreshing}
                onReload={props.onReload}
              />
            ) : undefined
          }
          referenced={referenced}
          busy={busy}
          diagnosticsAvailable={!!props.diagnostics}
          syncEnabled={
            saved.uptime_kuma_enabled && saved.official_status_enabled
          }
          save={saveSources}
        />
      </fieldset>
      <ConfirmDialog
        open={!!confirmation}
        onOpenChange={(open) => {
          if (!open) setConfirmation(undefined)
        }}
        disabled={confirmationDisabled}
        title={t('Confirm paid probes')}
        desc={confirmationText}
        confirmText={
          confirmation && 'save' in confirmation
            ? t('Confirm and save')
            : t('Run paid probe')
        }
        handleConfirm={() => {
          if (!confirmation || confirmationDisabled) return
          setConfirmation(undefined)
          if ('save' in confirmation) void saveSettings(confirmation.save)
          else probe.run(confirmation)
        }}
      />
      <AddProbeGroupDialog
        open={showAddGroupDialog}
        onOpenChange={setShowAddGroupDialog}
        groupSearch={groupSearch}
        onGroupSearchChange={setGroupSearch}
        isLoading={!readyToAdd}
        failed={adminGroupsQuery.isError || systemModelsQuery.isError}
        modelsReady={readyToAdd}
        onRetry={() => {
          void adminGroupsQuery.refetch()
          void systemModelsQuery.refetch()
        }}
        availableAdminGroups={availableAdminGroups}
        hasUnaddedGroups={
          unaddedAdminGroups.length > 0 && (!modelsReady || assigned.length > 0)
        }
        modelsByGroup={catalog?.assigned ?? {}}
        contentLang={contentLang}
        onSelectAdminGroup={handleSelectAdminGroup}
        onAddAllGroups={handleAddAllGroups}
      />
    </>
  )
}

function PartialProbeReport(props: {
  results: ProbeTargetResult[]
  onReviewed: () => void
}) {
  const { t } = useTranslation()
  const report = useRef<HTMLDivElement>(null)
  useEffect(() => {
    report.current?.focus()
  }, [])
  const labels = {
    up: t('Sent · Healthy'),
    down: t('Sent · Abnormal'),
    skipped: t('Not sent'),
    unconfirmed: t('Unconfirmed'),
  }
  return (
    <Alert
      ref={report}
      tabIndex={-1}
      className='focus-visible:ring-ring focus-visible:ring-2 focus-visible:outline-none'
    >
      <AlertTitle>{t('Paid probe run partially completed')}</AlertTitle>
      <AlertDescription className='min-w-0 space-y-2'>
        <span>
          {t(
            'Repeating the batch may incur duplicate charges. Only retry targets confirmed as not sent.'
          )}
        </span>
        {props.results.length > 0 && (
          <ul className='divide-border divide-y'>
            {props.results.map((target) => (
              <li
                key={`${target.groupId}:${target.model}`}
                className='flex flex-wrap items-center justify-between gap-x-3 gap-y-1 py-1.5'
              >
                <span className='text-foreground min-w-0 font-mono wrap-anywhere'>
                  {target.groupId} / {target.model}
                </span>
                <Badge
                  variant={
                    target.status === 'unconfirmed' ? 'warning' : 'outline'
                  }
                >
                  {target.sent && target.status === 'unconfirmed'
                    ? t('Sent · Result unconfirmed')
                    : labels[target.status]}
                </Badge>
              </li>
            ))}
          </ul>
        )}
        <Button
          type='button'
          size='sm'
          variant='outline'
          onClick={props.onReviewed}
        >
          {t('I have reviewed the results')}
        </Button>
      </AlertDescription>
    </Alert>
  )
}

function MonitorConflict(props: {
  busy: boolean
  onReload: () => Promise<void>
}) {
  const { t } = useTranslation()
  return (
    <Alert variant='destructive'>
      <AlertDescription className='flex flex-wrap items-center justify-between gap-2'>
        {t(
          'Monitoring settings changed. Reloading discards all unsaved monitoring changes.'
        )}
        <Button
          type='button'
          size='sm'
          variant='outline'
          disabled={props.busy}
          onClick={() => void props.onReload()}
        >
          {t('Reload monitoring settings')}
        </Button>
      </AlertDescription>
    </Alert>
  )
}

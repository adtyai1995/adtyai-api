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
import type {
  ColumnFiltersState,
  OnChangeFn,
  PaginationState,
  RowSelectionState,
  SortingState,
  VisibilityState,
} from '@tanstack/react-table'
import { Copy, Plus } from 'lucide-react'
import {
  forwardRef,
  memo,
  useCallback,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  DataTableBulkActions,
  DataTablePagination,
  DataTableRow,
  DataTableToolbar,
  DataTableView,
  useDataTable,
} from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { useModelPricing } from '@/features/model-pricing/api'
import {
  buildModelRow,
  type ModelRow,
} from '@/features/model-pricing/model-pricing-snapshots'
import {
  applyPricingDraft,
  pricingOptions,
  pricingRows,
} from '@/features/model-pricing/pricing'
import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'
import { useMediaQuery } from '@/hooks/use-media-query'
import {
  type ModelPricingIssue,
  useModelPricingIssues,
} from '@/lib/pricing-issues'

import {
  ModelPricingIssueDetails,
  ModelPricingIssueSummary,
} from './model-pricing-issue-alerts'
import {
  ModelPricingEditorPanel,
  type ModelPricingEditorPanelHandle,
  ModelPricingSheet,
  type ModelRatioData,
} from './model-pricing-sheet'
import {
  buildEditableModelData,
  buildModelRows,
  countModelModes,
  deleteModelFromPricingOptions,
  modelRatioEditorPropsEqual,
  readColumnVisibility,
  restoreModelInPricingOptions,
  writeColumnVisibility,
  type ModelRatioVisualEditorProps,
} from './model-ratio-editor-helpers'
import {
  buildModelRatioColumns,
  PRICE_ATTENTION_FILTER,
  TASK_PRICING_MODE_FILTER,
} from './model-ratio-table-columns'
import { PriceChangeCard } from './price-change-diff'

export type ModelRatioVisualEditorHandle = {
  commitOpenEditor: () => Promise<Record<string, string> | boolean>
  closeEditor: () => void
}

const ModelRatioVisualEditorComponent = forwardRef<
  ModelRatioVisualEditorHandle,
  ModelRatioVisualEditorProps
>(function ModelRatioVisualEditor(
  {
    savedModelPrice,
    savedModelRatio,
    savedCacheRatio,
    savedCreateCacheRatio,
    savedCompletionRatio,
    savedImageRatio,
    savedAudioRatio,
    savedAudioCompletionRatio,
    savedBillingMode,
    savedBillingExpr,
    savedPluginBillingExpr = '{}',
    modelPrice,
    modelRatio,
    cacheRatio,
    createCacheRatio,
    completionRatio,
    imageRatio,
    audioRatio,
    audioCompletionRatio,
    billingMode,
    billingExpr,
    pluginBillingExpr = '{}',
    candidateModelNames,
    candidateModelsLoading,
    filterMode = 'all',
    onChange,
    onSave,
    isSaving,
    onEditorDirtyChange,
  },
  ref
) {
  const { t } = useTranslation()
  const { models: pricingModels } = usePricingData()
  const isMobile = useMediaQuery('(max-width: 767px)')
  const [sheetOpen, setSheetOpen] = useState(false)
  const [editorOpen, setEditorOpen] = useState(false)
  const [editData, setEditData] = useState<ModelRatioData | null>(null)
  const [panelDirty, setPanelDirty] = useState(false)
  const pricingConfig = useModelPricing(
    editData?.name ? [editData.name] : [],
    Boolean(editData?.name)
  )
  const pricingIssuesQuery = useModelPricingIssues()
  const [sorting, setSorting] = useState<SortingState>([])
  const [columnFiltersOverride, setColumnFiltersOverride] =
    useState<ColumnFiltersState | null>(null)
  const [globalFilter, setGlobalFilter] = useState('')
  const [toolbarVersion, setToolbarVersion] = useState(0)
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const editorPanelRef = useRef<ModelPricingEditorPanelHandle>(null)
  // Read through a ref so table columns do not rebuild on row open.
  const editingModelNameRef = useRef<string | null>(null)
  useEffect(() => {
    editingModelNameRef.current = editData?.name ?? null
  }, [editData])
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: 20,
  })
  const [columnVisibility, setColumnVisibility] =
    useState<VisibilityState>(readColumnVisibility)

  useEffect(() => {
    writeColumnVisibility(columnVisibility)
  }, [columnVisibility])

  const taskModelNames = useMemo(
    () =>
      new Set(
        pricingModels
          .filter(
            (model) =>
              model.billing_usage_schema &&
              Object.keys(model.billing_usage_schema).length > 0
          )
          .map((model) => model.model_name)
      ),
    [pricingModels]
  )

  const pricingIssues = useMemo(() => {
    const byModel = new Map<string, ModelPricingIssue[]>()
    for (const issue of pricingIssuesQuery.data ?? []) {
      byModel.set(issue.model_name, [
        ...(byModel.get(issue.model_name) ?? []),
        issue,
      ])
    }
    return byModel
  }, [pricingIssuesQuery.data])

  const savedOptions = useMemo(
    () =>
      pricingOptions({
        ModelPrice: savedModelPrice,
        ModelRatio: savedModelRatio,
        CompletionRatio: savedCompletionRatio,
        CacheRatio: savedCacheRatio,
        CreateCacheRatio: savedCreateCacheRatio,
        ImageRatio: savedImageRatio,
        AudioRatio: savedAudioRatio,
        AudioCompletionRatio: savedAudioCompletionRatio,
        BillingMode: savedBillingMode,
        BillingExpr: savedBillingExpr,
        PluginBillingExpr: savedPluginBillingExpr,
      }),
    [
      savedModelPrice,
      savedModelRatio,
      savedCompletionRatio,
      savedCacheRatio,
      savedCreateCacheRatio,
      savedImageRatio,
      savedAudioRatio,
      savedAudioCompletionRatio,
      savedBillingMode,
      savedBillingExpr,
      savedPluginBillingExpr,
    ]
  )
  const draftOptions = useMemo(
    () =>
      pricingOptions({
        ModelPrice: modelPrice,
        ModelRatio: modelRatio,
        CompletionRatio: completionRatio,
        CacheRatio: cacheRatio,
        CreateCacheRatio: createCacheRatio,
        ImageRatio: imageRatio,
        AudioRatio: audioRatio,
        AudioCompletionRatio: audioCompletionRatio,
        BillingMode: billingMode,
        BillingExpr: billingExpr,
        PluginBillingExpr: pluginBillingExpr,
      }),
    [
      modelPrice,
      modelRatio,
      completionRatio,
      cacheRatio,
      createCacheRatio,
      imageRatio,
      audioRatio,
      audioCompletionRatio,
      billingMode,
      billingExpr,
      pluginBillingExpr,
    ]
  )

  const models = useMemo(
    () =>
      buildModelRows(
        savedOptions,
        draftOptions,
        filterMode,
        candidateModelNames,
        pricingIssues.keys()
      ),
    [candidateModelNames, filterMode, pricingIssues, savedOptions, draftOptions]
  )

  const modeCounts = useMemo(
    () => countModelModes(models, taskModelNames),
    [models, taskModelNames]
  )
  const attentionCount = useMemo(
    () => models.filter((model) => pricingIssues.has(model.name)).length,
    [models, pricingIssues]
  )
  const defaultColumnFilters = useMemo<ColumnFiltersState>(
    () =>
      filterMode === 'all' && attentionCount > 0
        ? [{ id: 'name', value: [PRICE_ATTENTION_FILTER] }]
        : [],
    [filterMode, attentionCount]
  )
  const columnFilters = columnFiltersOverride ?? defaultColumnFilters
  const handleColumnFiltersChange = useCallback<OnChangeFn<ColumnFiltersState>>(
    (updater) => {
      setColumnFiltersOverride((previous) =>
        typeof updater === 'function'
          ? updater(previous ?? defaultColumnFilters)
          : updater
      )
      setPagination((previous) => ({ ...previous, pageIndex: 0 }))
    },
    [defaultColumnFilters]
  )
  const showingAttention = columnFilters.some(
    (filter) =>
      filter.id === 'name' &&
      Array.isArray(filter.value) &&
      filter.value.includes(PRICE_ATTENTION_FILTER)
  )

  const handleEdit = useCallback(
    (model: ModelRow) => {
      // A pending deletion has no draft to edit; it offers undo instead.
      if (model.isDraftDeleted) return
      setEditData(buildEditableModelData(model))
      setEditorOpen(true)
      if (isMobile) setSheetOpen(true)
    },
    [isMobile]
  )

  const closeEditor = useCallback(() => {
    setEditData(null)
    setEditorOpen(false)
    setSheetOpen(false)
  }, [])

  // The panel does not report when it closes, so only an open one counts.
  const editorShown = isMobile ? sheetOpen : editorOpen
  useEffect(() => {
    onEditorDirtyChange?.(editorShown && panelDirty)
  }, [editorShown, panelDirty, onEditorDirtyChange])

  const handleAdd = useCallback(() => {
    setEditData(null)
    setEditorOpen(true)
    if (isMobile) setSheetOpen(true)
  }, [isMobile])

  const handleGlobalFilterChange = useCallback<OnChangeFn<string>>(
    (updater) => {
      setGlobalFilter((previous) => {
        const next = typeof updater === 'function' ? updater(previous) : updater
        if (next !== previous) {
          setEditData(null)
          setEditorOpen(false)
          setSheetOpen(false)
        }
        return next
      })
    },
    []
  )

  const handleDelete = useCallback(
    (name: string) => {
      deleteModelFromPricingOptions(
        name,
        {
          modelPrice,
          modelRatio,
          cacheRatio,
          createCacheRatio,
          completionRatio,
          imageRatio,
          audioRatio,
          audioCompletionRatio,
          billingMode,
          billingExpr,
          pluginBillingExpr,
        },
        onChange
      )
      if (editingModelNameRef.current === name) closeEditor()
    },
    [
      closeEditor,
      modelPrice,
      modelRatio,
      cacheRatio,
      createCacheRatio,
      completionRatio,
      imageRatio,
      audioRatio,
      audioCompletionRatio,
      billingMode,
      billingExpr,
      pluginBillingExpr,
      onChange,
    ]
  )

  const handleRestore = useCallback(
    (name: string) => {
      restoreModelInPricingOptions(name, draftOptions, savedOptions, onChange)
      if (editingModelNameRef.current !== name) return
      const saved = pricingRows(savedOptions).find((row) => row.name === name)
      if (saved) handleEdit(buildModelRow(name, saved, saved))
      else closeEditor()
    },
    [draftOptions, savedOptions, onChange, handleEdit, closeEditor]
  )

  const columns = useMemo(
    () =>
      buildModelRatioColumns({
        onDelete: handleDelete,
        onRestore: handleRestore,
        onEdit: handleEdit,
        deleteDisabled: filterMode === 'unset',
        taskModelNames,
        pricingIssues,
        t,
      }),
    [
      handleEdit,
      handleDelete,
      handleRestore,
      filterMode,
      t,
      taskModelNames,
      pricingIssues,
    ]
  )

  const ensurePageInRange = useCallback((pageCount: number) => {
    setPagination((prev) =>
      pageCount > 0 && prev.pageIndex >= pageCount
        ? { ...prev, pageIndex: pageCount - 1 }
        : prev
    )
  }, [])

  const { table } = useDataTable({
    data: models,
    columns,
    getRowId: (row) => row.name,
    ensurePageInRange,
    sorting,
    columnFilters,
    globalFilter,
    columnVisibility,
    pagination,
    rowSelection,
    enableRowSelection: true,
    onSortingChange: setSorting,
    onColumnFiltersChange: handleColumnFiltersChange,
    onGlobalFilterChange: handleGlobalFilterChange,
    onColumnVisibilityChange: setColumnVisibility,
    onPaginationChange: setPagination,
    onRowSelectionChange: setRowSelection,
    autoResetPageIndex: false,
    globalFilterFn: (row, _columnId, filterValue) => {
      const searchValue = String(filterValue).toLowerCase()
      return row.original.name.toLowerCase().includes(searchValue)
    },
  })

  const persistPricingData = useCallback(
    (data: ModelRatioData, targetNames: string[] = [data.name]) => {
      const updated = applyPricingDraft(draftOptions, data, targetNames)
      for (const [key, value] of Object.entries(updated)) onChange(key, value)
      return updated
    },
    [draftOptions, onChange]
  )

  const handleBatchCopy = useCallback(async () => {
    if (!editData) {
      toast.error(t('Open a source model first'))
      return
    }

    let sourceData = editData
    if (editorOpen && editorPanelRef.current) {
      const committed = await editorPanelRef.current.commitDraft()
      if (!committed) return
      sourceData = committed
      setEditData(committed)
    }

    const targetNames = table
      .getFilteredSelectedRowModel()
      .rows.map((row) => row.original.name)

    if (targetNames.length === 0) {
      toast.error(t('Select at least one target model'))
      return
    }

    persistPricingData(sourceData, [
      ...new Set([sourceData.name, ...targetNames]),
    ])
    table.resetRowSelection()
    toast.success(
      t('Applied {{name}} pricing to {{count}} models', {
        name: sourceData.name,
        count: targetNames.length,
      })
    )
  }, [editData, editorOpen, persistPricingData, t, table])

  useImperativeHandle(
    ref,
    () => ({
      commitOpenEditor: async () => {
        if (!editorOpen || !editorPanelRef.current) return true
        const data = await editorPanelRef.current.commitDraft()
        if (!data) return false
        const updated = persistPricingData(data)
        setEditData(data)
        return updated
      },
      closeEditor,
    }),
    [editorOpen, persistPricingData, closeEditor]
  )

  const hasRows = table.getRowModel().rows.length > 0

  let emptyStateText = t('No models configured. Use Add model to get started.')
  if (table.getState().globalFilter) {
    emptyStateText = t('No models match your search')
  } else if (table.getState().columnFilters.length > 0) {
    emptyStateText = t('No models match the selected filters')
  } else if (filterMode === 'unset') {
    emptyStateText = candidateModelsLoading
      ? t('Loading...')
      : t('No models with unset prices')
  }

  const editIssues = editData ? pricingIssues.get(editData.name) : undefined
  const editRow = editData
    ? models.find((model) => model.name === editData.name)
    : undefined
  const changedEditRow = editRow?.isDraftChanged ? editRow : undefined
  const scrollHeader =
    changedEditRow || editIssues ? (
      <>
        {changedEditRow && (
          <PriceChangeCard
            row={changedEditRow}
            onUndo={() => handleRestore(changedEditRow.name)}
          />
        )}
        {editIssues && <ModelPricingIssueDetails issues={editIssues} />}
      </>
    ) : undefined

  const activeConfigEntry = pricingConfig.data?.entries.find(
    (entry) => entry.model_name === editData?.name
  )

  return (
    <div className='flex min-h-0 flex-1 flex-col gap-4'>
      {filterMode === 'all' && (
        <ModelPricingIssueSummary
          count={attentionCount}
          showingAttention={showingAttention}
          onShowAll={() => {
            setToolbarVersion((version) => version + 1)
            table.setColumnFilters([])
            table.setGlobalFilter('')
            table.setPageIndex(0)
          }}
          onReview={() => {
            const model = models.find((row) => pricingIssues.has(row.name))
            if (!model) return
            setToolbarVersion((version) => version + 1)
            setGlobalFilter('')
            table.setColumnFilters([
              { id: 'name', value: [PRICE_ATTENTION_FILTER] },
            ])
            table.setPageIndex(0)
            handleEdit(model)
          }}
        />
      )}
      <div
        role='region'
        aria-label={t('Model prices')}
        className='grid min-h-0 flex-1 grid-rows-[minmax(0,1fr)] gap-4 md:grid-cols-[minmax(300px,0.72fr)_minmax(520px,1.28fr)] xl:grid-cols-[minmax(320px,0.68fr)_minmax(640px,1.32fr)]'
      >
        <div className='flex min-h-0 min-w-0 flex-col gap-3'>
          <DataTableToolbar
            key={toolbarVersion}
            table={table}
            searchPlaceholder={t('Search models...')}
            searchDebounceMs={250}
            filters={[
              {
                columnId: 'billingMode',
                title: t('Mode'),
                options: [
                  {
                    label: 'Per-token (deprecated)',
                    value: 'per-token',
                    count: modeCounts['per-token'],
                  },
                  {
                    label: 'Per-request (deprecated)',
                    value: 'per-request',
                    count: modeCounts['per-request'],
                  },
                  {
                    label: 'Expression',
                    value: 'tiered_expr',
                    count: modeCounts.tiered_expr,
                  },
                  {
                    label: 'Expression - Task pricing',
                    value: TASK_PRICING_MODE_FILTER,
                    count: modeCounts[TASK_PRICING_MODE_FILTER],
                  },
                ],
              },
              {
                columnId: 'name',
                title: t('Price status'),
                options: [
                  {
                    label: 'Price needs attention',
                    value: PRICE_ATTENTION_FILTER,
                    count: attentionCount,
                  },
                ],
              },
            ]}
            preActions={
              filterMode === 'unset' ? undefined : (
                <Button onClick={handleAdd}>
                  <Plus data-icon='inline-start' />
                  {t('Add model')}
                </Button>
              )
            }
          />

          {!hasRows ? (
            <div className='border-border bg-card text-muted-foreground rounded-[14px] border p-8 text-center'>
              {emptyStateText}
            </div>
          ) : (
            <DataTableView
              table={table}
              containerClassName='min-h-0 flex-1 rounded-md'
              tableContainerClassName='h-full'
              tableClassName='min-w-[852px] table-fixed'
              tableHeaderClassName='[&_tr]:border-b-0'
              splitHeaderScrollClassName='h-full'
              bodyContainerClassName='[scrollbar-gutter:stable]'
              splitHeader
              pinnedColumns={[
                {
                  columnId: 'actions',
                  side: 'right',
                },
              ]}
              colgroup={
                <colgroup>
                  <col className='w-9' />
                  <col className='w-[300px]' />
                  <col className='w-[120px]' />
                  <col className='w-[300px]' />
                  <col className='w-auto' />
                </colgroup>
              }
              renderRow={(row, { getCellClassName }) => (
                <DataTableRow
                  key={row.id}
                  row={row}
                  className={
                    editData?.name === row.original.name
                      ? 'bg-muted/45 hover:bg-muted/50 data-[state=selected]:bg-muted group'
                      : 'group'
                  }
                  getColumnClassName={(columnId) =>
                    columnId === 'actions' &&
                    editData?.name === row.original.name
                      ? getCellClassName(columnId, 'bg-muted')
                      : getCellClassName(columnId)
                  }
                  onClick={(event) => {
                    const target = event.target as HTMLElement
                    if (!event.currentTarget.contains(target)) return
                    if (target.closest('button, [role="checkbox"]')) return
                    handleEdit(row.original)
                  }}
                />
              )}
            />
          )}

          {hasRows && <DataTablePagination table={table} />}
        </div>

        <div className='hidden min-h-0 min-w-0 md:block'>
          {editorOpen ? (
            <ModelPricingEditorPanel
              ref={editorPanelRef}
              editData={editData}
              scrollHeader={scrollHeader}
              onDirtyChange={setPanelDirty}
              pluginVariants={activeConfigEntry?.plugin_variants}
              usageSchema={activeConfigEntry?.usage_schema}
              onSave={onSave}
              isSaving={isSaving}
              className='h-full min-h-0'
            />
          ) : (
            <div className='border-border bg-muted/25 text-muted-foreground flex h-full min-h-0 flex-col items-center justify-center gap-3 rounded-[14px] border p-6 text-center'>
              <div className='text-foreground text-base font-medium'>
                {t('Select a model to edit pricing')}
              </div>
              <p className='max-w-sm text-sm'>
                {t(
                  'Use the full-width table to scan prices, then select a row to edit it here.'
                )}
              </p>
              {filterMode !== 'unset' && (
                <Button variant='outline' onClick={handleAdd}>
                  <Plus data-icon='inline-start' />
                  {t('Add model')}
                </Button>
              )}
            </div>
          )}
        </div>
      </div>

      <DataTableBulkActions table={table} entityName={t('model')}>
        <Button size='sm' disabled={!editData} onClick={handleBatchCopy}>
          <Copy data-icon='inline-start' />
          {editData
            ? t('Copy {{name}} pricing', { name: editData.name })
            : t('Open a source model first')}
        </Button>
      </DataTableBulkActions>

      {isMobile && (
        <ModelPricingSheet
          ref={editorPanelRef}
          open={sheetOpen}
          onOpenChange={setSheetOpen}
          editData={editData}
          scrollHeader={scrollHeader}
          onDirtyChange={setPanelDirty}
          pluginVariants={activeConfigEntry?.plugin_variants}
          usageSchema={activeConfigEntry?.usage_schema}
          onSave={onSave}
          isSaving={isSaving}
        />
      )}
    </div>
  )
})

export const ModelRatioVisualEditor = memo(
  ModelRatioVisualEditorComponent,
  modelRatioEditorPropsEqual
)

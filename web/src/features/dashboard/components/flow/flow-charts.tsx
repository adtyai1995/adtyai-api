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
import { CircleAlert, Route } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { Skeleton } from '@/components/ui/skeleton'
import { getFlowQuotaDates } from '@/features/dashboard/api'
import {
  buildDashboardFlowData,
  buildFlowSankeySpec,
  buildQueryParams,
  flowNodeFilterFromSankeyDatum,
  flowSankeyDatumValue,
  getDefaultDays,
  getFlowStages,
} from '@/features/dashboard/lib'
import {
  flowDisplayState,
  requireSuccessfulFlowRows,
} from '@/features/dashboard/lib/flow-selection'
import { FLOW_MASK_TEXT } from '@/features/dashboard/lib/flow/types'
import type {
  DashboardFilters,
  FlowLinkSelection,
  FlowMetric,
  FlowNodeFilter,
  FlowNodeKind,
  FlowOverflowMode,
  FlowRole,
} from '@/features/dashboard/types'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { canViewAllLogs } from '@/lib/adty-permissions'
import { useChartPalette } from '@/lib/chart-theme'
import { formatQuota } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useThemeColor } from '@/lib/theme-color'
import { computeTimeRange } from '@/lib/time'
import { useChartTheme } from '@/lib/use-chart-theme'
import { VChartCore, type IVChart } from '@/lib/vchart-core'
import { VCHART_OPTION } from '@/lib/vchart-runtime'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  DEFAULT_FLOW_TOP_NODE_LIMIT,
  FLOW_METRIC_LABEL_KEYS,
  FLOW_OTHER_NODE_LABEL_KEYS,
  MIN_VISIBLE_STAGES,
  flowChartEventDatum,
  flowNodeFilterKey,
  formatFlowMetricNumber,
  isSameFlowNodeFilter,
  toggleSelectedNodeFilter,
  toggleSelectedValue,
  type FlowChartPointerEvent,
} from './flow-chart-helpers'
import { FlowStageToggles } from './flow-stage-toggles'
import { FlowToolbar } from './flow-toolbar'

interface FlowChartsProps {
  filters?: DashboardFilters
  // When false, sensitive node labels are masked in the rendered Sankey.
  sensitiveVisible?: boolean
}

export function FlowCharts(props: FlowChartsProps) {
  const { t } = useTranslation()
  const { resolvedTheme, themeReady } = useChartTheme()
  const chartPalette = useChartPalette()
  const textColor = useThemeColor('--foreground')
  const currency = useSystemConfigStore((state) => state.config.currency)
  const chartInstanceRef = useRef<IVChart | null>(null)
  const user = useAuthStore((state) => state.auth.user)
  const userId = user?.id
  const isRoot = Boolean(user?.role && user.role >= ROLE.SUPER_ADMIN)
  const isAdmin = canViewAllLogs(user)
  let flowRole: FlowRole = 'user'
  if (isRoot) {
    flowRole = 'root'
  } else if (isAdmin) {
    flowRole = 'admin'
  }
  const [metric, setMetric] = useState<FlowMetric>('quota')
  const [topNodeLimit, setTopNodeLimit] = useState(DEFAULT_FLOW_TOP_NODE_LIMIT)
  const [overflowMode, setOverflowMode] =
    useState<FlowOverflowMode>('aggregate')
  const [selectedUsers, setSelectedUsers] = useState<string[]>([])
  const [selectedNodes, setSelectedNodes] = useState<FlowNodeFilter[]>([])
  const [activeFlowNode, setActiveFlowNode] = useState<
    FlowNodeFilter | undefined
  >()
  const [activeFlowLink, setActiveFlowLink] = useState<
    FlowLinkSelection | undefined
  >()
  const [hiddenStages, setHiddenStages] = useState<FlowNodeKind[]>([])

  const stages = useMemo(() => getFlowStages(flowRole), [flowRole])
  const visibleStages = useMemo(
    () => stages.filter((stage) => !hiddenStages.includes(stage)),
    [stages, hiddenStages]
  )

  useEffect(() => {
    const visible = new Set(visibleStages)
    setSelectedNodes((prev) => {
      const next = prev.filter((filter) => visible.has(filter.kind))
      return next.length === prev.length ? prev : next
    })
    setActiveFlowNode((prev) =>
      prev && visible.has(prev.kind) ? prev : undefined
    )
    setActiveFlowLink(undefined)
  }, [visibleStages])

  const toggleStage = useCallback(
    (stage: FlowNodeKind) => {
      setHiddenStages((prev) => {
        const hidden = new Set(prev)
        if (hidden.has(stage)) {
          hidden.delete(stage)
        } else {
          const remaining = stages.filter((item) => !hidden.has(item)).length
          if (remaining <= MIN_VISIBLE_STAGES) return prev
          hidden.add(stage)
        }
        return stages.filter((item) => hidden.has(item))
      })
    },
    [stages]
  )

  const timeRange = useMemo(
    () =>
      computeTimeRange(
        getDefaultDays(props.filters?.time_granularity),
        props.filters?.start_timestamp,
        props.filters?.end_timestamp
      ),
    [
      props.filters?.end_timestamp,
      props.filters?.start_timestamp,
      props.filters?.time_granularity,
    ]
  )
  const flowQueryParams = useMemo(
    () => buildQueryParams(timeRange, props.filters),
    [props.filters, timeRange]
  )

  const {
    data: flowRows,
    error: flowError,
    isError,
    isLoading,
  } = useAuthQuery({
    queryKey: ['dashboard', 'flow', userId, flowQueryParams, flowRole],
    enabled: Boolean(userId),
    queryFn: async ({ signal }) =>
      requireServerSuccess(
        await getFlowQuotaDates(flowQueryParams, isAdmin, signal)
      ),
    select: (res) =>
      requireSuccessfulFlowRows(res, t('Please try again later.')),
    staleTime: 60_000,
  })

  const maskSensitive = props.sensitiveVisible === false
  const flowData = useMemo(
    () =>
      buildDashboardFlowData(isLoading ? [] : (flowRows ?? []), metric, {
        role: flowRole,
        selectedUsers,
        selectedNodes,
        activeNode: activeFlowNode,
        activeLink: activeFlowLink,
        visibleStages,
        topNodeLimit,
        overflowMode,
        maskSensitive,
        translate: t,
        colorPalette: chartPalette,
        deletedTokenLabel: (tokenId) => t('Deleted ({{id}})', { id: tokenId }),
        otherNodeLabel: (kind) => t(FLOW_OTHER_NODE_LABEL_KEYS[kind]),
      }),
    [
      flowRole,
      flowRows,
      isLoading,
      metric,
      overflowMode,
      activeFlowNode,
      activeFlowLink,
      selectedNodes,
      selectedUsers,
      topNodeLimit,
      visibleStages,
      maskSensitive,
      chartPalette,
      t,
    ]
  )

  const nodeFilterStages = useMemo(
    () => visibleStages.filter((stage) => stage !== 'user'),
    [visibleStages]
  )
  const nodeFilterOptions = useMemo(
    () =>
      flowData.filterOptions.nodes.filter((option) => option.kind !== 'user'),
    [flowData.filterOptions.nodes]
  )
  const metricLabel = t(FLOW_METRIC_LABEL_KEYS[metric])
  const formatNodeMetricValue = useCallback(
    (value: number) => {
      void currency
      return metric === 'quota'
        ? formatQuota(value)
        : formatFlowMetricNumber(value)
    },
    [currency, metric]
  )
  const userFilterOptions = useMemo(() => {
    const options = flowData.filterOptions.users.map((item) => ({
      label: `${item.label} · ${formatNodeMetricValue(item.valueRaw)}`,
      value: item.value,
    }))
    if (maskSensitive) {
      const present = new Set(options.map((item) => item.value))
      for (const value of selectedUsers) {
        if (!present.has(value)) options.push({ value, label: FLOW_MASK_TEXT })
      }
    }
    return options
  }, [
    flowData.filterOptions.users,
    formatNodeMetricValue,
    maskSensitive,
    selectedUsers,
  ])

  const toggleFlowNodeFilter = useCallback((filter: FlowNodeFilter) => {
    if (filter.kind === 'user') {
      setSelectedUsers((prev) => toggleSelectedValue(prev, filter.id))
      return
    }
    setSelectedNodes((prev) => toggleSelectedNodeFilter(prev, filter))
  }, [])

  const removeFlowNodeFilter = useCallback((filter: FlowNodeFilter) => {
    if (filter.kind === 'user') {
      setSelectedUsers((prev) => prev.filter((item) => item !== filter.id))
      return
    }
    const key = flowNodeFilterKey(filter)
    setSelectedNodes((prev) =>
      prev.filter((item) => flowNodeFilterKey(item) !== key)
    )
  }, [])

  const clearFlowNodeFilters = useCallback(() => {
    setSelectedNodes([])
  }, [])

  const handleChartPointerDown = useCallback((event: FlowChartPointerEvent) => {
    const datum = flowChartEventDatum(event)
    const filter = flowNodeFilterFromSankeyDatum(datum)
    if (filter) {
      setActiveFlowLink(undefined)
      setActiveFlowNode((prev) =>
        isSameFlowNodeFilter(prev, filter) ? undefined : filter
      )
      return
    }

    const source = flowSankeyDatumValue(datum, 'source')
    const target = flowSankeyDatumValue(datum, 'target')
    if (typeof source === 'string' && typeof target === 'string') {
      setActiveFlowNode(undefined)
      setActiveFlowLink((prev) =>
        prev && prev.source === source && prev.target === target
          ? undefined
          : { source, target }
      )
      return
    }

    setActiveFlowNode(undefined)
    setActiveFlowLink(undefined)
    chartInstanceRef.current?.clearState('selected')
    chartInstanceRef.current?.clearState('blur')
  }, [])

  const chartTitle = t('Flow')
  const flowSpec = useMemo(() => {
    void currency
    return buildFlowSankeySpec(
      flowData.flow,
      chartTitle,
      formatQuota,
      {
        quota: t('Quota'),
        tokens: t('Tokens'),
        requests: t('Requests'),
        share: t('Share'),
      },
      textColor
    )
  }, [chartTitle, currency, flowData.flow, t, textColor])

  const chartTheme = resolvedTheme === 'dark' ? 'dark' : 'light'
  const chartSpec = useMemo(
    () => ({
      ...flowSpec,
      theme: chartTheme,
      background: 'transparent',
    }),
    [chartTheme, flowSpec]
  )

  const displayState = flowDisplayState({
    isLoading,
    isError,
    linkCount: flowData.flow.links.length,
    themeReady: themeReady && textColor !== undefined,
  })

  useEffect(() => {
    if (displayState !== 'chart') {
      chartInstanceRef.current = null
    }
  }, [displayState])

  useEffect(
    () => () => {
      chartInstanceRef.current = null
    },
    []
  )

  const flowErrorMessage =
    flowError instanceof Error
      ? flowError.message
      : t('Please try again later.')

  let chartContent = (
    <VChartCore
      spec={chartSpec}
      option={VCHART_OPTION}
      onReady={(instance) => {
        chartInstanceRef.current = instance
      }}
      onPointerDown={handleChartPointerDown}
    />
  )
  if (displayState === 'loading') {
    chartContent = <Skeleton className='h-full w-full' />
  } else if (displayState === 'error') {
    chartContent = (
      <div className='flex h-full items-center justify-center p-4'>
        <Alert variant='destructive' className='max-w-md'>
          <CircleAlert />
          <AlertTitle>{t('Failed to load')}</AlertTitle>
          <AlertDescription>{flowErrorMessage}</AlertDescription>
        </Alert>
      </div>
    )
  } else if (displayState === 'empty') {
    chartContent = (
      <Empty className='h-full border-0 py-10'>
        <EmptyHeader>
          <EmptyMedia>
            <Route />
          </EmptyMedia>
          <EmptyTitle className='text-[14px] font-semibold'>
            {t('No flow data available')}
          </EmptyTitle>
          <EmptyDescription className='text-dim text-[13px]'>
            {t('No data available')}
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }

  return (
    <div className='flex flex-col gap-3'>
      <FlowToolbar
        maskSensitive={maskSensitive}
        metric={metric}
        onMetricChange={setMetric}
        topNodeLimit={topNodeLimit}
        onTopNodeLimitChange={setTopNodeLimit}
        overflowMode={overflowMode}
        onOverflowModeChange={setOverflowMode}
        nodeFilterStages={nodeFilterStages}
        metricLabel={metricLabel}
        formatNodeMetricValue={formatNodeMetricValue}
        nodeFilterOptions={nodeFilterOptions}
        selectedNodes={selectedNodes}
        onToggleNode={toggleFlowNodeFilter}
        onRemoveNode={removeFlowNodeFilter}
        onClearNodes={clearFlowNodeFilters}
        isAdmin={isAdmin}
        userFilterOptions={userFilterOptions}
        selectedUsers={selectedUsers}
        onSelectedUsersChange={setSelectedUsers}
        isLoading={isLoading}
      />

      <div className='bg-card border-border overflow-hidden rounded-[14px] border'>
        <FlowStageToggles
          chartTitle={chartTitle}
          stages={stages}
          hiddenStages={hiddenStages}
          onToggleStage={toggleStage}
        />
        <div className='h-[560px] p-1.5 sm:h-[680px] sm:p-2 2xl:h-[760px]'>
          {chartContent}
        </div>
      </div>
    </div>
  )
}

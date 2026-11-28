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
/* eslint-disable react-refresh/only-export-components */
import type {
  EventCallback,
  ExtendEventParam,
  IInitOption,
  ISpec,
  ITheme,
  IVChart,
} from '@visactor/vchart/esm/core'
import { useEffect, useRef } from 'react'

import { VCHART_OPTION } from './vchart'

export type { ExtendEventParam, IInitOption, ISpec, ITheme, IVChart }

type VChartCoreRuntime = {
  VChart: (typeof import('@visactor/vchart/esm/core'))['VChart']
  ThemeManager: (typeof import('@visactor/vchart/esm/core'))['ThemeManager']
}

let runtimePromise: Promise<VChartCoreRuntime> | null = null

/**
 * Lazily load `@visactor/vchart/esm/core` and register ONLY the chart types and
 * components actually used by the app (bar, area, line, pie, sankey, common,
 * cartesian axes, discrete legend, tooltip, crosshair, label, title, animation
 * and standard highlight interactions).
 *
 * Clears the cached promise on failure so transient chunk load errors recover
 * cleanly on retry.
 */
export function ensureVChartCore(): Promise<VChartCoreRuntime> {
  if (!runtimePromise) {
    runtimePromise = Promise.all([
      import('@visactor/vchart/esm/core'),
      import('@visactor/vchart/esm/chart/bar/bar'),
      import('@visactor/vchart/esm/chart/area/area'),
      import('@visactor/vchart/esm/chart/line/line'),
      import('@visactor/vchart/esm/chart/pie/pie'),
      import('@visactor/vchart/esm/chart/sankey/sankey'),
      import('@visactor/vchart/esm/chart/common/common'),
      import('@visactor/vchart/esm/component/axis/cartesian/linear-axis'),
      import('@visactor/vchart/esm/component/axis/cartesian/band-axis'),
      import('@visactor/vchart/esm/component/axis/cartesian/time-axis'),
      import('@visactor/vchart/esm/component/legend/discrete/legend'),
      import('@visactor/vchart/esm/component/tooltip/tooltip'),
      import('@visactor/vchart/esm/component/crosshair/cartesian'),
      import('@visactor/vchart/esm/component/label/label'),
      import('@visactor/vchart/esm/component/title/title'),
      import('@visactor/vchart/esm/plugin/components/tooltip-handler'),
      import('@visactor/vchart/esm/plugin/chart/formatter'),
      import('@visactor/vchart/esm/plugin/other'),
      import('@visactor/vchart/esm/interaction'),
    ])
      .then(
        ([
          core,
          bar,
          area,
          line,
          pie,
          sankey,
          common,
          linearAxis,
          bandAxis,
          timeAxis,
          legend,
          tooltip,
          crosshair,
          label,
          title,
          tooltipHandler,
          formatter,
          otherPlugin,
          interaction,
        ]) => {
          core.VChart.useRegisters([
            bar.registerBarChart,
            area.registerAreaChart,
            line.registerLineChart,
            pie.registerPieChart,
            sankey.registerSankeyChart,
            common.registerCommonChart,
            linearAxis.registerCartesianLinearAxis,
            bandAxis.registerCartesianBandAxis,
            timeAxis.registerCartesianTimeAxis,
            legend.registerDiscreteLegend,
            tooltip.registerTooltip,
            crosshair.registerCartesianCrossHair,
            label.registerLabel,
            title.registerTitle,
            tooltipHandler.registerDomTooltipHandler,
            tooltipHandler.registerCanvasTooltipHandler,
            formatter.registerFormatPlugin,
            otherPlugin.registerAnimate,
            otherPlugin.registerReactAttributePlugin,
            otherPlugin.registerHtmlAttributePlugin,
            interaction.registerElementActive,
            interaction.registerElementActiveByLegend,
            interaction.registerElementHighlightByLegend,
            interaction.registerElementHighlightByName,
            interaction.registerElementHighlightByGroup,
            interaction.registerElementHighlightByKey,
          ])
          return {
            VChart: core.VChart,
            ThemeManager: core.ThemeManager,
          }
        }
      )
      .catch((error: unknown) => {
        runtimePromise = null
        throw error
      })
  }
  return runtimePromise
}

export async function registerVChartTheme(
  name: string,
  theme: ITheme
): Promise<void> {
  const { ThemeManager } = await ensureVChartCore()
  ThemeManager.registerTheme(name, theme)
}

export async function setVChartTheme(theme: 'light' | 'dark'): Promise<void> {
  const { ThemeManager } = await ensureVChartCore()
  ThemeManager.setCurrentTheme(theme)
}

export interface VChartCoreProps {
  spec: ISpec | Record<string, unknown>
  option?: Partial<IInitOption>
  className?: string
  style?: React.CSSProperties
  onReady?: (instance: IVChart) => void
  onPointerDown?: EventCallback<ExtendEventParam>
}

/**
 * Lightweight React wrapper around `@visactor/vchart/esm/core`.
 * Drop-in replacement for `<VChart />` from `@visactor/react-vchart` without
 * bundling unused VChart chart types (maps, radar, wordcloud, gauge, etc.).
 */
export function VChartCore({
  spec,
  option,
  className,
  style,
  onReady,
  onPointerDown,
}: VChartCoreProps) {
  const containerRef = useRef<HTMLDivElement | null>(null)
  const instanceRef = useRef<IVChart | null>(null)
  const specRef = useRef(spec)
  const optionRef = useRef(option)
  const onReadyRef = useRef(onReady)
  const onPointerDownRef = useRef(onPointerDown)
  const mountedSpecAppliedRef = useRef(false)

  specRef.current = spec
  optionRef.current = option
  onReadyRef.current = onReady
  onPointerDownRef.current = onPointerDown

  useEffect(() => {
    const dom = containerRef.current
    if (!dom) return

    let disposed = false
    let chart: IVChart | null = null
    const handlePointerDown: EventCallback<ExtendEventParam> = (event) => {
      onPointerDownRef.current?.(event)
    }

    ensureVChartCore()
      .then(({ VChart }) => {
        if (disposed || !containerRef.current) return
        const mergedOption: IInitOption = {
          ...VCHART_OPTION,
          ...optionRef.current,
          dom: containerRef.current,
        }
        chart = new VChart(specRef.current as ISpec, mergedOption)
        instanceRef.current = chart
        mountedSpecAppliedRef.current = true
        if (onPointerDownRef.current) {
          chart.on('pointerdown', handlePointerDown)
        }
        void Promise.resolve(chart.renderAsync())
          .then(() => {
            if (!disposed && chart) {
              onReadyRef.current?.(chart)
            }
          })
          .catch(() => {
            // Render errors on unmounting containers are safe to ignore.
          })
      })
      .catch(() => {
        // Chunk load failures clear runtimePromise so a retry can recover.
      })

    return () => {
      disposed = true
      mountedSpecAppliedRef.current = false
      if (chart) {
        try {
          chart.off('pointerdown', handlePointerDown)
          chart.release()
        } catch {
          // Ignore release errors during unmount.
        }
      }
      if (instanceRef.current === chart) {
        instanceRef.current = null
      }
    }
  }, [])

  useEffect(() => {
    const chart = instanceRef.current
    if (!chart || !mountedSpecAppliedRef.current) return
    void Promise.resolve(chart.updateSpec(spec as ISpec)).catch(() => {
      // Ignore update errors when a chart is mid-teardown.
    })
  }, [spec])

  return (
    <div
      ref={containerRef}
      className={className}
      style={{ width: '100%', height: '100%', ...style }}
    />
  )
}

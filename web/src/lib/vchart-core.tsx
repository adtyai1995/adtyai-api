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
import { useEffect, useLayoutEffect, useRef, type CSSProperties } from 'react'

import {
  ensureVChartCore,
  VCHART_OPTION,
  type EventCallback,
  type ExtendEventParam,
  type IInitOption,
  type ISpec,
  type ITheme,
  type IVChart,
} from './vchart-runtime'

export type { ExtendEventParam, IInitOption, ISpec, ITheme, IVChart }

export interface VChartCoreProps {
  spec: ISpec | Record<string, unknown>
  option?: Partial<IInitOption>
  className?: string
  style?: CSSProperties
  onReady?: (instance: IVChart) => void
  onPointerDown?: EventCallback<ExtendEventParam>
}

/**
 * Lightweight React wrapper around `@visactor/vchart/esm/core`.
 * Pure component module (runtime helpers live in `vchart-runtime.ts`).
 */
export function VChartCore(props: VChartCoreProps) {
  const containerRef = useRef<HTMLDivElement | null>(null)
  const instanceRef = useRef<IVChart | null>(null)
  const specRef = useRef(props.spec)
  const optionRef = useRef(props.option)
  const onReadyRef = useRef(props.onReady)
  const onPointerDownRef = useRef(props.onPointerDown)
  const mountedSpecAppliedRef = useRef(false)

  useLayoutEffect(() => {
    specRef.current = props.spec
    optionRef.current = props.option
    onReadyRef.current = props.onReady
    onPointerDownRef.current = props.onPointerDown
  }, [props.spec, props.option, props.onReady, props.onPointerDown])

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
        chart.on('pointerdown', handlePointerDown)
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
    void Promise.resolve(chart.updateSpec(props.spec as ISpec)).catch(() => {
      // Ignore update errors when a chart is mid-teardown.
    })
  }, [props.spec])

  return (
    <div
      ref={containerRef}
      className={props.className}
      style={{ width: '100%', height: '100%', ...props.style }}
    />
  )
}

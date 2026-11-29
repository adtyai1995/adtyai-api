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
  EventCallback,
  ExtendEventParam,
  IInitOption,
  ISpec,
  ITheme,
  IVChart,
} from '@visactor/vchart/esm/core'

export type {
  EventCallback,
  ExtendEventParam,
  IInitOption,
  ISpec,
  ITheme,
  IVChart,
}

export const VCHART_OPTION = {
  mode: 'desktop-browser',
} as const

type VChartCoreRuntime = {
  VChart: (typeof import('./vchart-bundle'))['VChart']
  ThemeManager: (typeof import('./vchart-bundle'))['ThemeManager']
}

let runtimePromise: Promise<VChartCoreRuntime> | null = null

/**
 * Lazily loads the consolidated VChart runtime in a single async chunk so
 * opening the dashboard does not trigger a multi-chunk request waterfall.
 */
export function ensureVChartCore(): Promise<VChartCoreRuntime> {
  if (!runtimePromise) {
    runtimePromise = import('./vchart-bundle')
      .then((bundle) => ({
        VChart: bundle.VChart,
        ThemeManager: bundle.ThemeManager,
      }))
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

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
import { useEffect, useState } from 'react'

import { useTheme } from '@/context/theme-provider'

import { resolveThemeColor } from './theme-color'

/**
 * The shared chart palette driven by the `--chart-1` … `--chart-5` tokens in
 * `styles/theme.css`.
 */
const CHART_PALETTE_VARS = [
  '--chart-1',
  '--chart-2',
  '--chart-3',
  '--chart-4',
  '--chart-5',
] as const

/**
 * Multi-hue fallback matching `styles/theme.css` `--chart-1` … `--chart-5`
 * (blue, teal, green, purple, rose), used when computed styles are unavailable
 * (SSR, jsdom).
 */
const CHART_PALETTE_FALLBACK = {
  light: ['#2563eb', '#0d9488', '#16a34a', '#9333ea', '#e11d48'],
  dark: ['#60a5fa', '#2dd4bf', '#4ade80', '#c084fc', '#fb7185'],
} as const

const HEX_COLOUR = /^#(?:[0-9a-f]{3}|[0-9a-f]{6}|[0-9a-f]{8})$/i

function isDarkTheme(): boolean {
  if (typeof document === 'undefined') return false
  return document.documentElement.classList.contains('dark')
}

/**
 * Resolve one CSS token to a colour canvas charts accept. Reads from `<body>`
 * first so `data-theme-preset` overrides apply; hex values are used directly
 * and `oklch()` / `color-mix()` tokens are normalized through `resolveThemeColor`.
 */
function readPaletteEntry(token: string, fallback: string): string {
  if (typeof document === 'undefined') return fallback
  const target = document.body ?? document.documentElement
  const raw = getComputedStyle(target).getPropertyValue(token).trim()
  if (HEX_COLOUR.test(raw)) return raw
  if (!raw) return fallback
  return resolveThemeColor(token) ?? fallback
}

/** The palette for the active theme and preset, read from CSS variables. */
export function readChartPalette(): string[] {
  const fallback = isDarkTheme()
    ? CHART_PALETTE_FALLBACK.dark
    : CHART_PALETTE_FALLBACK.light
  return CHART_PALETTE_VARS.map((token, index) =>
    readPaletteEntry(token, fallback[index] ?? fallback[0])
  )
}

/** Repeats the theme palette to cover an ordinal scale of `length` series. */
export function chartPaletteRange(
  length: number,
  palette: readonly string[] = readChartPalette()
): string[] {
  if (length <= 0 || palette.length === 0) return []
  return Array.from(
    { length },
    (_, index) => palette[index % palette.length] as string
  )
}

/**
 * The palette, re-read when the light/dark class or the theme preset changes.
 * Chart components remount on theme change, so this keeps the series colours
 * in sync with the CSS variables they came from.
 */
export function useChartPalette(): string[] {
  const { resolvedTheme } = useTheme()
  const [palette, setPalette] = useState<string[]>(readChartPalette)

  useEffect(() => {
    const update = () => setPalette(readChartPalette())
    update()

    const observer = new MutationObserver(update)
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class'],
    })
    return () => observer.disconnect()
  }, [resolvedTheme])

  return palette
}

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
  ADVANCED_CUSTOM_MODEL_LIST_PATH,
  isAdvancedCustomIncomingPathAllowed,
  isAdvancedCustomManagementPath,
} from '../../lib/advanced-custom'
import type { AdvancedCustomRoute } from '../../types'

export const routeEditorGridClassName =
  'lg:grid-cols-[minmax(9rem,0.9fr)_minmax(0,1fr)_minmax(0,1.25fr)_minmax(0,1.1fr)_minmax(0,0.85fr)_5.5rem_7rem]'

export const upstreamPathDescriptionKey =
  'Use a path to append it to the channel Base URL, or enter a full URL to override the Base URL for this route.'

export type AdvancedCustomRouteRow = {
  route: AdvancedCustomRoute
  routeKey: string
  index: number
}

export type AdvancedCustomRouteGroup = {
  incomingPath: string
  routeRows: AdvancedCustomRouteRow[]
}

export function getOptionLabel(
  options: ReadonlyArray<{ value: string; label: string }>,
  value: string
): string {
  return options.find((option) => option.value === value)?.label || value
}

export function getRouteIncomingPath(route: AdvancedCustomRoute): string {
  return (route.incoming_path || '').trim()
}

export function isCatchAllRoute(route: AdvancedCustomRoute): boolean {
  return !route.models || route.models.length === 0
}

export function buildRouteGroups(
  routeRows: AdvancedCustomRouteRow[]
): AdvancedCustomRouteGroup[] {
  const groups: AdvancedCustomRouteGroup[] = []
  const groupByPath = new Map<string, AdvancedCustomRouteGroup>()

  for (const routeRow of routeRows) {
    const incomingPath = getRouteIncomingPath(routeRow.route)
    let group = groupByPath.get(incomingPath)
    if (!group) {
      group = { incomingPath, routeRows: [] }
      groupByPath.set(incomingPath, group)
      groups.push(group)
    }
    group.routeRows.push(routeRow)
  }

  return groups
}

export function updateGroupIncomingPathRoutes(
  routes: AdvancedCustomRoute[],
  group: AdvancedCustomRouteGroup,
  resolvedIncomingPath: string
): AdvancedCustomRoute[] {
  const groupRouteIndexes = new Set(
    group.routeRows.map((routeRow) => routeRow.index)
  )
  return routes.map((route, routeIndex) => {
    if (!groupRouteIndexes.has(routeIndex)) return route
    if (resolvedIncomingPath === ADVANCED_CUSTOM_MODEL_LIST_PATH) {
      return {
        ...route,
        incoming_path: resolvedIncomingPath,
        upstream_path: ADVANCED_CUSTOM_MODEL_LIST_PATH,
        converter: 'none' as const,
        models: [],
      }
    }
    const converter = route.converter || 'none'
    return {
      ...route,
      incoming_path: resolvedIncomingPath,
      converter: isAdvancedCustomIncomingPathAllowed(
        resolvedIncomingPath,
        converter
      )
        ? converter
        : 'none',
    }
  })
}

function swapRoutesWithKeys(
  routes: AdvancedCustomRoute[],
  allRouteRows: AdvancedCustomRouteRow[],
  fromIndex: number,
  toIndex: number
): { nextRoutes: AdvancedCustomRoute[]; nextRouteKeys: string[] } | null {
  if (fromIndex === toIndex) return null
  const nextRoutes = [...routes]
  const nextRouteKeys = allRouteRows.map((routeRow) => routeRow.routeKey)
  const fromRoute = nextRoutes[fromIndex]
  nextRoutes[fromIndex] = nextRoutes[toIndex]
  nextRoutes[toIndex] = fromRoute
  const fromRouteKey = nextRouteKeys[fromIndex]
  nextRouteKeys[fromIndex] = nextRouteKeys[toIndex]
  nextRouteKeys[toIndex] = fromRouteKey
  return { nextRoutes, nextRouteKeys }
}

export function moveRouteWithinGroupRoutes(
  routes: AdvancedCustomRoute[],
  allRouteRows: AdvancedCustomRouteRow[],
  index: number,
  direction: -1 | 1
): { nextRoutes: AdvancedCustomRoute[]; nextRouteKeys: string[] } | null {
  const incomingPath = getRouteIncomingPath(routes[index])
  const samePathIndexes = routes
    .map((route, routeIndex) => ({ route, routeIndex }))
    .filter(({ route }) => getRouteIncomingPath(route) === incomingPath)
    .map(({ routeIndex }) => routeIndex)
  const position = samePathIndexes.indexOf(index)
  const nextIndex = samePathIndexes.at(position + direction)
  if (nextIndex === undefined) return null
  return swapRoutesWithKeys(routes, allRouteRows, index, nextIndex)
}

export function moveRouteToGroupEndRoutes(
  routes: AdvancedCustomRoute[],
  allRouteRows: AdvancedCustomRouteRow[],
  index: number
): { nextRoutes: AdvancedCustomRoute[]; nextRouteKeys: string[] } | null {
  const incomingPath = getRouteIncomingPath(routes[index])
  let lastSamePathIndex = -1
  for (let routeIndex = routes.length - 1; routeIndex >= 0; routeIndex -= 1) {
    if (getRouteIncomingPath(routes[routeIndex]) === incomingPath) {
      lastSamePathIndex = routeIndex
      break
    }
  }
  if (lastSamePathIndex < 0 || index === lastSamePathIndex) return null

  const nextRoutes = [...routes]
  const nextRouteKeys = allRouteRows.map((routeRow) => routeRow.routeKey)
  const [route] = nextRoutes.splice(index, 1)
  const [routeKey] = nextRouteKeys.splice(index, 1)
  nextRoutes.splice(lastSamePathIndex, 0, route)
  nextRouteKeys.splice(lastSamePathIndex, 0, routeKey)
  return { nextRoutes, nextRouteKeys }
}

export function fixCatchAllOrderRoutes(
  routes: AdvancedCustomRoute[],
  allRouteRows: AdvancedCustomRouteRow[],
  routeRows: AdvancedCustomRouteRow[]
): { nextRoutes: AdvancedCustomRoute[]; nextRouteKeys: string[] } {
  const routeRowsByPath = new Map<string, AdvancedCustomRouteRow[]>()
  for (const routeRow of routeRows) {
    const incomingPath = getRouteIncomingPath(routeRow.route)
    routeRowsByPath.set(incomingPath, [
      ...(routeRowsByPath.get(incomingPath) || []),
      routeRow,
    ])
  }

  const orderedRowsByPath = new Map<string, AdvancedCustomRouteRow[]>()
  for (const [incomingPath, rows] of routeRowsByPath) {
    orderedRowsByPath.set(incomingPath, [
      ...rows.filter((routeRow) => !isCatchAllRoute(routeRow.route)),
      ...rows.filter((routeRow) => isCatchAllRoute(routeRow.route)),
    ])
  }

  const nextRows = routeRows.map((routeRow) => {
    const incomingPath = getRouteIncomingPath(routeRow.route)
    const orderedRows = orderedRowsByPath.get(incomingPath)
    return orderedRows?.shift() || routeRow
  })
  const orderedRoutes = [...nextRows]
  const orderedRouteKeys = [...nextRows]
  return {
    nextRoutes: routes.map((route) =>
      isAdvancedCustomManagementPath(getRouteIncomingPath(route))
        ? route
        : orderedRoutes.shift()?.route || route
    ),
    nextRouteKeys: allRouteRows.map((routeRow) =>
      isAdvancedCustomManagementPath(getRouteIncomingPath(routeRow.route))
        ? routeRow.routeKey
        : orderedRouteKeys.shift()?.routeKey || routeRow.routeKey
    ),
  }
}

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
import { createFileRoute, redirect } from '@tanstack/react-router'

import { UsageLogs } from '@/features/usage-logs'
import {
  isUsageLogsSectionId,
  USAGE_LOGS_DEFAULT_SECTION,
} from '@/features/usage-logs/section-registry'
import {
  asOptionalEnumArrayCatch,
  asOptionalNumber,
  asOptionalNumberCatch,
  asOptionalStringCatch,
} from '@/lib/route-search'

const LOG_TYPE_VALUES = ['0', '1', '2', '3', '4', '5', '6', '7'] as const
type LogTypeValue = (typeof LOG_TYPE_VALUES)[number]

interface UsageLogsSearch {
  page?: number
  pageSize?: number
  type?: string[]
  filter?: string
  model?: string
  token?: string
  channel?: string
  group?: string
  username?: string
  requestId?: string
  upstreamRequestId?: string
  startTime?: number
  endTime?: number
}

function parseLogTypeSearch(value: unknown): LogTypeValue[] | undefined {
  if (value == null || value === '') return undefined
  const list = Array.isArray(value) ? value : [value]
  return asOptionalEnumArrayCatch(list, LOG_TYPE_VALUES)
}

function validateUsageLogsSearch(
  search: Record<string, unknown>
): UsageLogsSearch {
  return {
    page: asOptionalNumberCatch(search.page, 1),
    pageSize: asOptionalNumberCatch(search.pageSize, undefined),
    type: parseLogTypeSearch(search.type),
    filter: asOptionalStringCatch(search.filter, ''),
    model: asOptionalStringCatch(search.model, ''),
    token: asOptionalStringCatch(search.token, ''),
    channel: asOptionalStringCatch(search.channel, ''),
    group: asOptionalStringCatch(search.group, ''),
    username: asOptionalStringCatch(search.username, ''),
    requestId: asOptionalStringCatch(search.requestId, ''),
    upstreamRequestId: asOptionalStringCatch(search.upstreamRequestId, ''),
    startTime: asOptionalNumber(search.startTime),
    endTime: asOptionalNumber(search.endTime),
  }
}

export const Route = createFileRoute('/_authenticated/usage-logs/$section')({
  beforeLoad: ({ params, search }) => {
    if (!isUsageLogsSectionId(params.section)) {
      throw redirect({
        to: '/usage-logs/$section',
        params: { section: USAGE_LOGS_DEFAULT_SECTION },
      })
    }
    // type 仅 common 使用，非 common 时清掉 URL 里的 type
    const hasTypeSearch = Array.isArray(search?.type)
      ? search.type.length > 0
      : search?.type != null
    if (params.section !== 'common' && hasTypeSearch) {
      throw redirect({
        to: '/usage-logs/$section',
        params: { section: params.section },
        search: { ...search, type: undefined },
        replace: true,
      })
    }
  },
  validateSearch: validateUsageLogsSearch,
  component: UsageLogs,
})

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

import { Channels } from '@/features/channels'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import {
  asEnumOrUndefined,
  asOptionalNumberCatch,
  asOptionalStringArrayCatch,
  asOptionalStringCatch,
} from '@/lib/route-search'
import { useAuthStore } from '@/stores/auth-store'

interface ChannelsSearch {
  page?: number
  pageSize?: number
  filter?: string
  status?: string[]
  type?: string[]
  group?: string[]
  channel_source?: string[]
  model?: string
}

function validateChannelsSearch(
  search: Record<string, unknown>
): ChannelsSearch {
  const rawSource = search.channel_source
  const source = asEnumOrUndefined(
    Array.isArray(rawSource) ? rawSource[0] : rawSource,
    ['official_pool', 'upstream_relay', 'missing'] as const
  )
  return {
    channel_source: source ? [source] : undefined,
    page: asOptionalNumberCatch(search.page, 1),
    pageSize: asOptionalNumberCatch(search.pageSize, undefined),
    filter: asOptionalStringCatch(search.filter, ''),
    status: asOptionalStringArrayCatch(search.status),
    type: asOptionalStringArrayCatch(search.type),
    group: asOptionalStringArrayCatch(search.group),
    model: asOptionalStringCatch(search.model, ''),
  }
}

export const Route = createFileRoute('/_authenticated/channels/')({
  beforeLoad: () => {
    const { auth } = useAuthStore.getState()

    if (!canAdmin(auth.user, ADTY_PERMISSIONS.CHANNEL_READ)) {
      throw redirect({
        to: '/403',
      })
    }
  },
  validateSearch: validateChannelsSearch,
  component: Channels,
})

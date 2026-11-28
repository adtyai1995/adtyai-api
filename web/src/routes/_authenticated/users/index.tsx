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

import { Users } from '@/features/users'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import {
  asOptionalEnumArrayCatch,
  asOptionalNumberCatch,
  asOptionalStringArrayCatch,
  asOptionalStringCatch,
} from '@/lib/route-search'
import { useAuthStore } from '@/stores/auth-store'

const USER_STATUS_VALUES = ['-1', '1', '2'] as const
const USER_ROLE_VALUES = ['1', '10', '100'] as const
const SITE_ID_PATTERN = /^(0|[1-9]\d*)$/

interface UsersSearch {
  page?: number
  pageSize?: number
  filter?: string
  status?: (typeof USER_STATUS_VALUES)[number][]
  role?: (typeof USER_ROLE_VALUES)[number][]
  group?: string[]
  site_id?: string[]
}

function parseSiteIdSearch(value: unknown): string[] | undefined {
  if (value === undefined) return undefined
  if (!Array.isArray(value) || value.length > 1) return []
  const valid = value.every(
    (item): item is string =>
      typeof item === 'string' &&
      SITE_ID_PATTERN.test(item) &&
      Number.isSafeInteger(Number(item))
  )
  return valid ? value : []
}

function validateUsersSearch(search: Record<string, unknown>): UsersSearch {
  return {
    page: asOptionalNumberCatch(search.page, 1),
    pageSize: asOptionalNumberCatch(search.pageSize, undefined),
    filter: asOptionalStringCatch(search.filter, ''),
    status: asOptionalEnumArrayCatch(search.status, USER_STATUS_VALUES),
    role: asOptionalEnumArrayCatch(search.role, USER_ROLE_VALUES),
    group: asOptionalStringArrayCatch(search.group),
    site_id: parseSiteIdSearch(search.site_id),
  }
}

export const Route = createFileRoute('/_authenticated/users/')({
  beforeLoad: () => {
    const { auth } = useAuthStore.getState()

    if (!canAdmin(auth.user, ADTY_PERMISSIONS.USER_READ)) {
      throw redirect({
        to: '/403',
      })
    }
  },
  validateSearch: validateUsersSearch,
  component: Users,
})

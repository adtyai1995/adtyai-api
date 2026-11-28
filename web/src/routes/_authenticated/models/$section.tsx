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

import { Models } from '@/features/models'
import {
  MODELS_SECTION_IDS,
  MODELS_DEFAULT_SECTION,
} from '@/features/models/section-registry'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import {
  asOptionalEnumArrayCatch,
  asOptionalNumberCatch,
  asOptionalStringArrayCatch,
  asOptionalStringCatch,
} from '@/lib/route-search'
import { useAuthStore } from '@/stores/auth-store'

const SQUARE_STATES = ['visible', 'unavailable', 'hidden', 'partial'] as const

interface ModelsSearch {
  vPage?: number
  vPageSize?: number
  vFilter?: string
  vAssociation?: string[]
  page?: number
  pageSize?: number
  filter?: string
  vendor?: string[]
  status?: string[]
  square_state?: (typeof SQUARE_STATES)[number][]
  sync?: string[]
}

function validateModelsSearch(search: Record<string, unknown>): ModelsSearch {
  return {
    vPage: asOptionalNumberCatch(search.vPage, 1),
    vPageSize: asOptionalNumberCatch(search.vPageSize, 20),
    vFilter: asOptionalStringCatch(search.vFilter, ''),
    vAssociation: asOptionalStringArrayCatch(search.vAssociation),
    page: asOptionalNumberCatch(search.page, 1),
    pageSize: asOptionalNumberCatch(search.pageSize, 10),
    filter: asOptionalStringCatch(search.filter, ''),
    vendor: asOptionalStringArrayCatch(search.vendor),
    status: asOptionalStringArrayCatch(search.status),
    square_state: asOptionalEnumArrayCatch(search.square_state, SQUARE_STATES),
    sync: asOptionalStringArrayCatch(search.sync),
  }
}

export const Route = createFileRoute('/_authenticated/models/$section')({
  beforeLoad: ({ params }) => {
    const { auth } = useAuthStore.getState()

    if (!canAdmin(auth.user, ADTY_PERMISSIONS.MODEL_READ)) {
      throw redirect({
        to: '/403',
      })
    }

    const validSections = MODELS_SECTION_IDS as unknown as string[]
    if (!validSections.includes(params.section)) {
      throw redirect({
        to: '/models/$section',
        params: { section: MODELS_DEFAULT_SECTION },
      })
    }
  },
  validateSearch: validateModelsSearch,
  component: Models,
})

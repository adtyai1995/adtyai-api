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
// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { getOwnerCustomers } from '../api'
import { CustomersPanel } from '../components/customers-panel'
import type { OwnerCustomer } from '../types'

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getOwnerCustomers: vi.fn(),
    lookupOwnerCustomer: vi.fn(),
  }
})

vi.mock('../components/customer-sheet', () => ({
  CustomerSheet: () => null,
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

describe('CustomersPanel RiskBadge whitelist (NEW-P1-07)', () => {
  beforeEach(() => {
    useAuthStore.setState((prev) => ({
      ...prev,
      auth: {
        ...prev.auth,
        accessToken: 'owner-token',
        user: {
          id: 50,
          username: 'owner_test',
          display_name: 'Owner',
          role: ROLE.USER,
          status: 1,
        } as never,
      },
    }))
  })

  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('renders only self_use and migration badges and hides partner_overlap or unknown flags', async () => {
    const items = [
      {
        id: 1,
        username: 'u_self',
        email: 'a@example.com',
        status: 1,
        group: 'default',
        created_at: 1_700_000_000,
        risk_flag: 'self_use',
        reviewed: false,
      },
      {
        id: 2,
        username: 'u_mig',
        email: 'b@example.com',
        status: 1,
        group: 'default',
        created_at: 1_700_000_100,
        risk_flag: 'migration',
        reviewed: false,
      },
      {
        id: 3,
        username: 'u_partner',
        email: 'c@example.com',
        status: 1,
        group: 'default',
        created_at: 1_700_000_200,
        risk_flag: 'partner_overlap',
        reviewed: false,
      },
      {
        id: 4,
        username: 'u_internal',
        email: 'd@example.com',
        status: 1,
        group: 'default',
        created_at: 1_700_000_300,
        risk_flag: 'internal_secret_flag',
        reviewed: false,
      },
    ] as unknown as OwnerCustomer[]

    vi.mocked(getOwnerCustomers).mockResolvedValue({
      total: items.length,
      page: 1,
      page_size: 20,
      items,
    })

    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    render(
      <QueryClientProvider client={client}>
        <CustomersPanel />
      </QueryClientProvider>
    )

    await waitFor(() => {
      expect(screen.getByText('Suspected self-use')).toBeTruthy()
      expect(screen.getByText('Suspected move from the main site')).toBeTruthy()
    })
    expect(screen.queryByText('Partner overlap')).toBeNull()
    expect(screen.queryByText('partner_overlap')).toBeNull()
    expect(screen.queryByText('internal_secret_flag')).toBeNull()
  })
})

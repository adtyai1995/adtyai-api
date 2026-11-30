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
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ModelPricingSection } from '../billing/model-pricing-section'
import {
  formatJsonForTextarea,
  normalizeJsonString,
  validateJsonString,
} from '../models/utils'

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

function renderWithQuery(ui: ReactNode) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>)
}

describe('ModelPricingSection single-track options resilience', () => {
  let getSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    vi.clearAllMocks()
    if (typeof window !== 'undefined' && !window.matchMedia) {
      window.matchMedia = () =>
        ({
          matches: false,
          media: '',
          onchange: null,
          addListener: () => {},
          removeListener: () => {},
          addEventListener: () => {},
          removeEventListener: () => {},
          dispatchEvent: () => false,
        }) as unknown as MediaQueryList
    }
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        user: {
          id: 1,
          username: 'root',
          role: ROLE.SUPER_ADMIN,
          group: 'default',
        } as never,
        accessToken: 'test-token',
      },
    }))
    getSpy = vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
      if (url === '/api/option/model_pricing') {
        return {
          data: {
            success: true,
            data: {
              entries: [
                {
                  model_name: 'gpt-4o',
                  version: 'v1',
                  configured: {},
                  effective: {
                    'billing_setting.billing_mode': 'tiered_expr',
                    'billing_setting.billing_expr': 'tier("input", 2.5)',
                  },
                },
              ],
              options: {
                'billing_setting.billing_expr': JSON.stringify({
                  'gpt-4o': 'tier("input", 2.5)',
                }),
                'billing_setting.billing_mode': JSON.stringify({
                  'gpt-4o': 'tiered_expr',
                }),
                'billing_setting.plugin_billing_expr': '{}',
              },
              empty_version: 'empty',
            },
          },
        } as never
      }
      if (url === '/api/option/model_pricing/issues') {
        return { data: { success: true, data: [] } } as never
      }
      if (url === '/api/pricing') {
        return {
          data: {
            success: true,
            data: [],
            vendors: [],
            group_ratio: {},
            usable_group: {},
            supported_endpoint: {},
          },
        } as never
      }
      return { data: { success: true, data: [] } } as never
    })
  })

  afterEach(() => {
    getSpy.mockRestore()
    cleanup()
  })

  it('handles undefined and null JSON inputs safely in utils', () => {
    expect(normalizeJsonString(undefined)).toBe('')
    expect(normalizeJsonString(null)).toBe('')
    expect(normalizeJsonString(' { "a" : 1 } ')).toBe('{"a":1}')
    expect(formatJsonForTextarea(undefined)).toBe('')
    expect(formatJsonForTextarea(null)).toBe('')
    expect(validateJsonString(undefined).valid).toBe(true)
    expect(validateJsonString(null, { allowEmpty: false }).valid).toBe(false)
  })

  it('renders model pricing when snapshot omits legacy ratio keys', async () => {
    renderWithQuery(
      <ModelPricingSection exposeRatioEnabled={false} toolPricesDefault='{}' />
    )

    const modelCell = await screen.findByText('gpt-4o')
    expect(modelCell).toBeTruthy()

    fireEvent.click(modelCell)
    await waitFor(() => {
      expect(screen.getByText('Edit model pricing')).toBeTruthy()
    })
  })
})

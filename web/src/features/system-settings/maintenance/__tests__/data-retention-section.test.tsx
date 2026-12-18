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
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { DataRetentionSection } from '../data-retention-section'

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: vi.fn(),
    isActive: false,
    dialogProps: {
      state: { phase: 'idle' },
      onCancel: vi.fn(),
      onRetry: vi.fn(),
      onInputChange: vi.fn(),
      onVerify: vi.fn(),
    },
  }),
  SecureVerificationDialog: () => null,
}))

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

describe('DataRetentionSection task_artifacts read-only presentation', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    useAuthStore.setState((prev) => ({
      ...prev,
      auth: {
        ...prev.auth,
        user: {
          id: 1,
          username: 'root',
          role: ROLE.SUPER_ADMIN,
        } as never,
      },
    }))
  })

  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
    useAuthStore.getState().auth.reset()
  })

  it('renders task_artifacts as read-only without a retention-days input while keeping configurable categories editable', async () => {
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/adty/admin/data-retention') {
        return {
          data: {
            success: true,
            data: {
              categories: [
                {
                  category: 'api_usage_logs',
                  title: 'API usage logs and records',
                  auto_cleanable: true,
                  configured: false,
                  retention_days: null,
                  action: 'delete',
                  min_retention_days: 90,
                  allowed_actions: ['delete'],
                  default_behavior: 'no_automatic_deletion',
                  notes: 'Usage logs note',
                },
                {
                  category: 'task_artifacts',
                  title: 'Task inputs, outputs, and generated file references',
                  auto_cleanable: true,
                  configured: false,
                  retention_days: null,
                  action: 'delete',
                  allowed_actions: ['delete'],
                  default_behavior: 'no_automatic_deletion',
                  notes: 'Artifacts note',
                },
              ],
            },
          },
        } as never
      }
      return { data: { success: true, data: { runs: [] } } } as never
    })

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={qc}>
        <DataRetentionSection />
      </QueryClientProvider>
    )

    expect(
      await screen.findByText(
        'Task inputs, outputs, and generated file references'
      )
    ).toBeTruthy()
    expect(screen.getByText('Read-only (not auto-cleaned)')).toBeTruthy()
    expect(document.querySelector('#retention-days-task_artifacts')).toBeNull()
    expect(
      document.querySelector('#retention-days-api_usage_logs')
    ).not.toBeNull()
  })

  it('rejects retention_days below min_retention_days before requesting verification', async () => {
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/adty/admin/data-retention') {
        return {
          data: {
            success: true,
            data: {
              categories: [
                {
                  category: 'api_usage_logs',
                  title: 'API usage logs and records',
                  auto_cleanable: true,
                  configured: false,
                  retention_days: null,
                  action: 'delete',
                  min_retention_days: 90,
                  allowed_actions: ['delete'],
                  default_behavior: 'no_automatic_deletion',
                  notes: 'Usage logs note',
                },
              ],
            },
          },
        } as never
      }
      return { data: { success: true, data: { runs: [] } } } as never
    })
    const putSpy = vi.spyOn(api, 'put')

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={qc}>
        <DataRetentionSection />
      </QueryClientProvider>
    )

    const input = (await screen.findByLabelText(
      /Retention period/i
    )) as HTMLInputElement
    fireEvent.change(input, { target: { value: '30' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(putSpy).not.toHaveBeenCalled()
  })
})

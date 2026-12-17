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

import {
  staffEditablePermissions,
  staffRolePermissions,
} from '@/features/reseller/staff/lib/permissions'
import { api } from '@/lib/api'

import { BonusPanel } from '../components/bonus-panel'
import { StaffDialog } from '../components/staff-dialog'
import type { OwnerSite } from '../types'

const { verifyMock } = vi.hoisted(() => ({
  verifyMock: vi.fn(),
}))

vi.mock('../components/owner-verification-context', () => ({
  useOwnerVerification: () => ({
    verify: (...args: unknown[]) => verifyMock(...args),
  }),
}))

vi.mock('@/hooks/use-draft-navigation', () => ({
  useDraftNavigation: vi.fn(),
}))

vi.mock('@/hooks/use-sidebar-badges', () => ({
  invalidateSidebarBadges: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) => {
      if (!params) return key
      return Object.entries(params).reduce(
        (acc, [k, v]) => acc.replaceAll(`{{${k}}}`, String(v)),
        key
      )
    },
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

function renderWithQuery(ui: ReactNode) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>)
}

describe('subsite staff presets and BonusPanel high-bonus confirmation', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
  })

  it('includes tickets.manage for support and operations presets and removes manager option from StaffDialog', () => {
    expect(staffRolePermissions('support')).toEqual([
      'customers.read',
      'tickets.manage',
    ])
    expect(staffRolePermissions('operations')).toEqual([
      'customers.read',
      'customers.usage',
      'tickets.manage',
    ])
    expect(staffRolePermissions('finance')).toEqual([
      'customers.read',
      'customers.balance',
      'customers.topups',
      'customers.usage',
    ])
    expect(staffEditablePermissions('finance')).not.toContain('tickets.manage')
    expect(staffEditablePermissions('support')).not.toContain(
      'customers.balance'
    )
    expect(staffEditablePermissions('finance')).toContain('customers.disable')

    renderWithQuery(
      <StaffDialog siteId={7} staff={null} mode='create' onClose={vi.fn()} />
    )

    const roleSelect = screen.getByLabelText('Staff role') as HTMLSelectElement
    const roleValues = [...roleSelect.options].map((opt) => opt.value)
    expect(roleValues).toEqual(['support', 'finance', 'operations'])
    expect(roleValues).not.toContain('manager')

    const ticketCheckbox = screen.getByRole('checkbox', {
      name: 'Manage site tickets',
    })
    expect(ticketCheckbox.getAttribute('aria-checked')).toBe('true')
  })

  it('requires high-bonus confirmation dialog in BonusPanel when enabled rate > 20% and sends confirm_high_bonus', async () => {
    const putSpy = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: { site_id: 7 } },
    } as never)
    verifyMock.mockResolvedValue('owner-proof-token')

    const site = {
      id: 7,
      status: 'active',
      bonus_methods: [
        {
          method: 'usdt',
          enabled: true,
          rate: '0.05',
          authorized: true,
          enabled_by_main: true,
        },
      ],
    } as unknown as OwnerSite

    renderWithQuery(<BonusPanel site={site} />)

    const rateInput = screen.getByLabelText('Recharge bonus rate')
    fireEvent.change(rateInput, { target: { value: '0.25' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    expect(
      await screen.findByText('Confirm high recharge bonus rate')
    ).toBeTruthy()
    expect(verifyMock).not.toHaveBeenCalled()
    expect(putSpy).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Confirm and save' }))

    await waitFor(() => {
      expect(putSpy).toHaveBeenCalledWith(
        '/api/adty/site/bonus-methods',
        {
          method: 'usdt',
          enabled: true,
          rate: '0.25',
          confirm_high_bonus: true,
        },
        expect.objectContaining({
          headers: expect.objectContaining({
            'X-Security-Proof': 'owner-proof-token',
          }),
        })
      )
    })
  })

  it('omits plaintext staff password from Step-Up verify payload while sending it to the staff API', async () => {
    const postSpy = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { id: 91 } },
    } as never)
    verifyMock.mockResolvedValue('owner-staff-proof')

    renderWithQuery(
      <StaffDialog siteId={7} staff={null} mode='create' onClose={vi.fn()} />
    )

    fireEvent.change(screen.getByLabelText('Username'), {
      target: { value: 'support_one' },
    })
    fireEvent.change(screen.getByLabelText('Display name'), {
      target: { value: 'Support One' },
    })
    fireEvent.change(screen.getByLabelText('Password'), {
      target: { value: 'SuperSecretStaffPass123!' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(postSpy).toHaveBeenCalledTimes(1))
    expect(verifyMock).toHaveBeenCalledWith(
      'staff.create',
      7,
      expect.not.objectContaining({ password: expect.anything() })
    )
    expect(postSpy).toHaveBeenCalledWith(
      '/api/adty/site/staff',
      expect.objectContaining({
        username: 'support_one',
        password: 'SuperSecretStaffPass123!',
      }),
      expect.objectContaining({
        headers: expect.objectContaining({
          'X-Security-Proof': 'owner-staff-proof',
        }),
      })
    )
  })
})

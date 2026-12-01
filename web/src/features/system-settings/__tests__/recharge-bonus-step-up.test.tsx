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

import { RechargeBonusSection } from '../billing/recharge-bonus-section'

const { requestVerificationMock } = vi.hoisted(() => ({
  requestVerificationMock: vi.fn(),
}))

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: (...args: unknown[]) =>
      requestVerificationMock(...args),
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

function renderWithQuery(ui: ReactNode) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>)
}

describe('RechargeBonusSection step-up (adty.admin.bonus_method.write)', () => {
  let getSpy: ReturnType<typeof vi.spyOn>
  let putSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    vi.clearAllMocks()
    getSpy = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: { usdt: { enabled: true, rate: '0.025' } },
      },
    } as never)
    putSpy = vi.spyOn(api, 'put').mockResolvedValue({
      data: {
        success: true,
        data: { usdt: { enabled: true, rate: '0.05' } },
      },
    } as never)
  })

  afterEach(() => {
    getSpy.mockRestore()
    putSpy.mockRestore()
    cleanup()
  })

  it('requires adty.admin.bonus_method.write main_rates, preserves draft on cancel, and sends X-Security-Proof on verify', async () => {
    requestVerificationMock.mockResolvedValueOnce(null)
    renderWithQuery(<RechargeBonusSection />)

    const rateInput = await screen.findByLabelText('USDT Bonus rate')
    fireEvent.change(rateInput, { target: { value: '0.05' } })

    const saveBtn = screen.getByRole('button', { name: 'Save' })
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.bonus_method.write',
          context: { site_id: 0, action: 'main_rates' },
        })
      )
    })
    expect(putSpy).not.toHaveBeenCalled()
    expect((rateInput as HTMLInputElement).value).toBe('0.05')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-bonus-main',
    })
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(putSpy).toHaveBeenCalledWith(
        '/api/adty/admin/bonus-methods',
        { method: 'usdt', enabled: true, rate: '0.05' },
        expect.objectContaining({
          headers: expect.objectContaining({
            'X-Security-Proof': 'proof-bonus-main',
          }),
          singleUseAuthorization: true,
        })
      )
    })
  })

  it('requires high-bonus confirmation dialog and sends confirm_high_bonus when enabled rate exceeds 20%', async () => {
    putSpy.mockResolvedValueOnce({
      data: {
        success: true,
        data: { usdt: { enabled: true, rate: '0.25' } },
      },
    } as never)
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-high-bonus-main',
    })
    renderWithQuery(<RechargeBonusSection />)

    const rateInput = await screen.findByLabelText('USDT Bonus rate')
    fireEvent.change(rateInput, { target: { value: '0.25' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    expect(
      await screen.findByText('Confirm high recharge bonus rate')
    ).toBeTruthy()
    expect(requestVerificationMock).not.toHaveBeenCalled()
    expect(putSpy).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Confirm and save' }))

    await waitFor(() => {
      expect(putSpy).toHaveBeenCalledWith(
        '/api/adty/admin/bonus-methods',
        {
          method: 'usdt',
          enabled: true,
          rate: '0.25',
          confirm_high_bonus: true,
        },
        expect.objectContaining({
          headers: expect.objectContaining({
            'X-Security-Proof': 'proof-high-bonus-main',
          }),
          singleUseAuthorization: true,
        })
      )
    })
  })
})

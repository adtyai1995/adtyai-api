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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { WithdrawRulesPanel } from '../components/withdraw-rules-panel'

const { getAdminWithdrawRulesMock, saveAdminWithdrawRulesMock } = vi.hoisted(
  () => ({
    getAdminWithdrawRulesMock: vi.fn(),
    saveAdminWithdrawRulesMock: vi.fn(),
  })
)

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getAdminWithdrawRules: (...args: unknown[]) =>
      getAdminWithdrawRulesMock(...args),
    saveAdminWithdrawRules: (...args: unknown[]) =>
      saveAdminWithdrawRulesMock(...args),
  }
})

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: vi.fn().mockResolvedValue({ proof_token: 'proof-1' }),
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

function renderPanel() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={qc}>
      <WithdrawRulesPanel />
    </QueryClientProvider>
  )
}

describe('WithdrawRulesPanel USDT/USD rate bounds [0.95, 1.05]', () => {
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
    getAdminWithdrawRulesMock.mockResolvedValue({
      min_usd: '20',
      fee_usd: '1',
      usdt_usd_rate: '1',
    })
  })

  afterEach(() => {
    cleanup()
    useAuthStore.getState().auth.reset()
  })

  it('rejects USDT/USD rates outside [0.95, 1.05] and accepts inclusive boundary values', async () => {
    renderPanel()

    const rateInput = await screen.findByLabelText('USDT/USD rate')
    await waitFor(() => {
      expect((rateInput as HTMLInputElement).value).toBe('1')
    })
    const saveBtn = screen.getByRole('button', {
      name: 'Save',
    }) as HTMLButtonElement

    for (const invalid of ['0.9499', '1.0501', '7.2', '0']) {
      fireEvent.change(rateInput, { target: { value: invalid } })
      expect(saveBtn.disabled).toBe(true)
      expect(rateInput.getAttribute('aria-invalid')).toBe('true')
      expect(screen.getByText('Must be between 0.95 and 1.05')).toBeTruthy()
    }

    for (const valid of ['0.95', '1.0000', '1.05']) {
      fireEvent.change(rateInput, { target: { value: valid } })
      expect(saveBtn.disabled).toBe(false)
      expect(rateInput.getAttribute('aria-invalid')).toBe('false')
      expect(screen.queryByText('Must be between 0.95 and 1.05')).toBeNull()
    }
  })
})

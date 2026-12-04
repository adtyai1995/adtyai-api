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

describe('WithdrawRulesPanel', () => {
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
      revision: 14,
      min_usd: '20',
      networks: ['TRC20'],
      usdt_network_fees: { TRC20: '1' },
    })
  })

  afterEach(() => {
    cleanup()
    useAuthStore.getState().auth.reset()
  })

  it('saves minimum and fee without an exchange rate', async () => {
    renderPanel()
    const min = await screen.findByLabelText('Minimum withdrawal (USD)')
    await waitFor(() => expect((min as HTMLInputElement).value).toBe('20'))
    expect(screen.queryByLabelText('USDT/USD rate')).toBeNull()
    const fee = screen.getAllByRole('spinbutton')[0]
    const save = screen.getByRole('button', {
      name: 'Save',
    }) as HTMLButtonElement
    fireEvent.change(fee, { target: { value: '-1' } })
    expect(save.disabled).toBe(true)
    fireEvent.change(fee, { target: { value: '0' } })
    fireEvent.click(screen.getByRole('checkbox', { name: 'BEP20' }))
    fireEvent.click(save)
    await waitFor(() =>
      expect(saveAdminWithdrawRulesMock).toHaveBeenCalledWith(
        {
          expected_revision: 14,
          min_usd: '20',
          networks: ['TRC20', 'BEP20'],
          usdt_network_fees: { TRC20: '0' },
        },
        'proof-1'
      )
    )
  })
})

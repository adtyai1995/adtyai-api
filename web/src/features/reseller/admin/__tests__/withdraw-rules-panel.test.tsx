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
    t: (key: string, params?: Record<string, string>) =>
      key.replaceAll(
        /\{\{(\w+)\}\}/g,
        (_, name: string) => params?.[name] ?? ''
      ),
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
    saveAdminWithdrawRulesMock.mockReset()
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

  it('allows six-decimal fees while keeping the USD minimum at wallet precision', async () => {
    getAdminWithdrawRulesMock.mockResolvedValue({
      revision: 14,
      min_usd: '20.00000001',
      networks: ['TRC20'],
      usdt_network_fees: { TRC20: '0.12345678' },
    })
    renderPanel()
    const min = await screen.findByLabelText<HTMLInputElement>(
      'Minimum withdrawal (USD)'
    )
    await waitFor(() => expect(min.value).toBe('20.00000001'))
    const fee = screen.getAllByRole<HTMLInputElement>('spinbutton')[0]
    const save = screen.getByRole<HTMLButtonElement>('button', { name: 'Save' })
    expect(fee.value).toBe('0.12345678')
    expect(save.disabled).toBe(true)

    fireEvent.change(fee, { target: { value: '0.123456' } })
    fireEvent.click(save)
    await waitFor(() =>
      expect(saveAdminWithdrawRulesMock).toHaveBeenCalledWith(
        {
          expected_revision: 14,
          min_usd: '20.00000001',
          networks: ['TRC20'],
          usdt_network_fees: { TRC20: '0.123456' },
        },
        'proof-1'
      )
    )
  })

  it('does not block saving when a disabled chain holds a legacy eight-decimal fee', async () => {
    getAdminWithdrawRulesMock.mockResolvedValue({
      revision: 14,
      min_usd: '20',
      networks: ['TRC20'],
      usdt_network_fees: { TRC20: '1', BEP20: '0.12345678' },
    })
    saveAdminWithdrawRulesMock.mockResolvedValue(undefined)
    renderPanel()
    const min = await screen.findByLabelText<HTMLInputElement>(
      'Minimum withdrawal (USD)'
    )
    await waitFor(() => expect(min.value).toBe('20'))
    const save = screen.getByRole<HTMLButtonElement>('button', { name: 'Save' })
    expect(save.disabled).toBe(false)

    fireEvent.change(min, { target: { value: '25' } })
    fireEvent.click(save)
    await waitFor(() =>
      expect(saveAdminWithdrawRulesMock).toHaveBeenCalledWith(
        {
          expected_revision: 14,
          min_usd: '25',
          networks: ['TRC20'],
          usdt_network_fees: { TRC20: '1', BEP20: '0.12345678' },
        },
        'proof-1'
      )
    )
  })

  it.each([
    ['keeps edits across different chains', '2', true],
    ['requires explicit confirmation for a same-chain conflict', '4', false],
  ])('%s after a revision conflict', async (_name, updatedBep, canRetry) => {
    const original = {
      revision: 14,
      min_usd: '20',
      networks: ['TRC20', 'BEP20'],
      usdt_network_fees: { TRC20: '1', BEP20: '2' },
    }
    getAdminWithdrawRulesMock.mockResolvedValue(original)
    saveAdminWithdrawRulesMock
      .mockRejectedValueOnce({ response: { status: 409 } })
      .mockResolvedValueOnce(undefined)
    renderPanel()
    const bep = await screen.findByLabelText<HTMLInputElement>(
      'BEP20 withdrawal fee (USDT)'
    )
    const trc = screen.getByLabelText<HTMLInputElement>(
      'TRC20 withdrawal fee (USDT)'
    )
    await waitFor(() => expect(bep.value).toBe('2'))
    const save = screen.getByRole<HTMLButtonElement>('button', { name: 'Save' })
    fireEvent.change(bep, { target: { value: '3' } })
    getAdminWithdrawRulesMock.mockResolvedValue({
      ...original,
      revision: 15,
      min_usd: '25',
      usdt_network_fees: { TRC20: '5', BEP20: updatedBep },
    })
    fireEvent.click(save)
    await waitFor(() => expect(trc.value).toBe('5'))

    if (canRetry) {
      expect(screen.queryByRole('button', { name: 'Use my fee' })).toBeNull()
      expect(bep.value).toBe('3')
    } else {
      expect(
        screen.getByText(
          'The saved BEP20 fee changed to 4 USDT. Your draft is 3 USDT.'
        )
      ).toBeTruthy()
      expect(save.disabled).toBe(true)
      fireEvent.click(save)
      expect(saveAdminWithdrawRulesMock).toHaveBeenCalledTimes(1)
      fireEvent.click(screen.getByRole('button', { name: 'Use my fee' }))
    }

    await waitFor(() => expect(save.disabled).toBe(false))
    fireEvent.click(save)
    await waitFor(() =>
      expect(saveAdminWithdrawRulesMock).toHaveBeenLastCalledWith(
        {
          expected_revision: 15,
          min_usd: '25',
          networks: ['TRC20', 'BEP20'],
          usdt_network_fees: { TRC20: '5', BEP20: '3' },
        },
        'proof-1'
      )
    )
  })
})

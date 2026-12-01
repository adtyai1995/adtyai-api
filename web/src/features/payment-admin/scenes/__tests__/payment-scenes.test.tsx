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

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { PaymentSceneManager } from '..'
import {
  getPaymentScenes,
  savePaymentScenes,
  type PaymentSceneConfig,
} from '../api'

const { requestVerificationMock } = vi.hoisted(() => ({
  requestVerificationMock: vi.fn(),
}))

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: requestVerificationMock,
    isActive: false,
    cancel: vi.fn(),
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

vi.mock('@/hooks/use-draft-navigation', () => ({
  useDraftNavigation: vi.fn(),
}))

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getPaymentScenes: vi.fn(),
    savePaymentScenes: vi.fn(),
  }
})

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) => {
      if (!params) return key
      return Object.entries(params).reduce(
        (acc, [paramKey, val]) =>
          acc.replaceAll(`{{${paramKey}}}`, String(val)),
        key
      )
    },
  }),
}))

function renderWithQuery(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>)
}

const sampleSceneConfig: PaymentSceneConfig = {
  version: 7,
  provider_options: [{ provider: 'adty_bepusdt', label: 'BEpusdt' }],
  method_options: [
    {
      id: 'usdt.trc20',
      label: 'USDT · TRC20',
      currency: 'USDT',
      available: true,
    },
  ],
  scenes: [
    {
      key: 'wallet_default',
      name: 'Wallet Default',
      business: 'wallet_topup',
      enabled: true,
      providers: ['adty_bepusdt'],
      methods: ['usdt.trc20'],
      channel_ids: [],
      currencies: ['USDT'],
      site_scope: 'all',
      site_ids: [],
      user_types: [],
      min_usd: '1',
      max_usd: '0',
    },
  ],
}

describe('PaymentSceneManager step-up verification', () => {
  beforeEach(() => {
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        user: {
          id: 1,
          username: 'root',
          display_name: 'Root',
          role: ROLE.SUPER_ADMIN,
        } as never,
      },
    }))
    requestVerificationMock.mockResolvedValue({ proof_token: 'scene-proof-7' })
    vi.mocked(getPaymentScenes).mockResolvedValue(sampleSceneConfig)
    vi.mocked(savePaymentScenes).mockResolvedValue({
      ...sampleSceneConfig,
      version: 8,
    })
  })

  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('requests adty.payment_scene.update with expected_version when saving an edited scene', async () => {
    renderWithQuery(<PaymentSceneManager />)

    await waitFor(() => {
      expect(screen.getByText('Wallet Default')).toBeTruthy()
    })

    fireEvent.click(
      screen.getByRole('button', { name: 'Edit payment scene Wallet Default' })
    )

    await waitFor(() => {
      expect(screen.getByLabelText('Name')).toBeTruthy()
    })

    fireEvent.change(screen.getByLabelText('Name'), {
      target: { value: 'Wallet Updated' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save payment scene' }))

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Continue' })).toBeTruthy()
    })
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.payment_scene.update',
          context: { expected_version: 7 },
        })
      )
      expect(savePaymentScenes).toHaveBeenCalledWith(
        expect.objectContaining({
          version: 7,
          scenes: [expect.objectContaining({ name: 'Wallet Updated' })],
        }),
        'scene-proof-7'
      )
    })
  })

  it('requests adty.payment_scene.update with expected_version when deleting a scene', async () => {
    renderWithQuery(<PaymentSceneManager />)

    await waitFor(() => {
      expect(screen.getByText('Wallet Default')).toBeTruthy()
    })

    fireEvent.click(
      screen.getByRole('button', {
        name: 'Delete payment scene Wallet Default',
      })
    )
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Continue' })).toBeTruthy()
    })
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.payment_scene.update',
          context: { expected_version: 7 },
        })
      )
      expect(savePaymentScenes).toHaveBeenCalledWith(
        expect.objectContaining({
          version: 7,
          scenes: [],
        }),
        'scene-proof-7'
      )
    })
  })

  it('skips saving when verification is cancelled', async () => {
    requestVerificationMock.mockResolvedValueOnce(null)
    renderWithQuery(<PaymentSceneManager />)

    await waitFor(() => {
      expect(screen.getByText('Wallet Default')).toBeTruthy()
    })

    fireEvent.click(
      screen.getByRole('button', {
        name: 'Delete payment scene Wallet Default',
      })
    )
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Continue' })).toBeTruthy()
    })
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledTimes(1)
    })
    expect(savePaymentScenes).not.toHaveBeenCalled()
  })
})

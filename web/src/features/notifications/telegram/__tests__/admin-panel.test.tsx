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

import { TelegramAdminPanel } from '../admin-panel'

const { apiGetMock, apiPutMock, requestVerificationMock } = vi.hoisted(() => ({
  apiGetMock: vi.fn(),
  apiPutMock: vi.fn(),
  requestVerificationMock: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  api: {
    get: (...args: unknown[]) => apiGetMock(...args),
    put: (...args: unknown[]) => apiPutMock(...args),
    post: vi.fn(),
  },
  securityProofConfig: (proof: string) => ({
    headers: { 'X-Security-Proof': proof },
    singleUseAuthorization: true,
  }),
}))

vi.mock(
  '@/features/auth/secure-verification/hooks/use-secure-verification',
  () => ({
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
  })
)

vi.mock(
  '@/features/auth/secure-verification/components/secure-verification-dialog',
  () => ({
    SecureVerificationDialog: () => null,
  })
)

vi.mock('../bind-card', () => ({
  TelegramBindCard: () => null,
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}))

function renderPanel() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <TelegramAdminPanel />
    </QueryClientProvider>
  )
}

describe('TelegramAdminPanel webhook URL and secret_token guidance (P1-15)', () => {
  beforeEach(() => {
    requestVerificationMock.mockResolvedValue({ proof_token: 'tg-proof-1' })
    apiGetMock.mockResolvedValue({
      data: {
        success: true,
        data: {
          bots: [
            {
              purpose: 'user',
              bot_id: 1001,
              username: 'adty_user_bot',
              token_mask: '1234***abcd',
              enabled: true,
              identity_verified: true,
              saved_at: 1700000000,
              tested_at: 0,
              pending: 0,
              webhook_configured: true,
            },
          ],
        },
      },
    })
  })

  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('shows webhook URL without trailing secret and instructs using secret_token header', async () => {
    renderPanel()

    await waitFor(() => {
      expect(screen.getByText('@adty_user_bot')).toBeTruthy()
    })

    const urlNode = screen.getByText(/\/api\/adty\/telegram\/webhook\/user$/)
    expect(urlNode.textContent).not.toContain('<webhook_secret>')
    expect(
      screen.getByText(
        /setWebhook secret_token \(X-Telegram-Bot-Api-Secret-Token header\)/
      )
    ).toBeTruthy()
  })

  it('keeps webhook URL free of the rotated secret and renders secret_token guidance once saved', async () => {
    apiPutMock.mockResolvedValue({
      data: {
        success: true,
        data: { webhook_secret: 'super-secret-xyz' },
      },
    })

    renderPanel()

    await waitFor(() => {
      expect(screen.getByLabelText('Bot token')).toBeTruthy()
    })

    fireEvent.change(screen.getByLabelText('Bot token'), {
      target: { value: '999999:AA_TEST_TOKEN' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(screen.getByText('super-secret-xyz')).toBeTruthy()
    })

    const urlNode = screen.getByText(/\/api\/adty\/telegram\/webhook\/user$/)
    expect(urlNode.textContent).not.toContain('super-secret-xyz')
    expect(
      screen.getByText(
        /pass the Webhook secret in the secret_token parameter \(sent in the X-Telegram-Bot-Api-Secret-Token header\)/
      )
    ).toBeTruthy()
  })
})

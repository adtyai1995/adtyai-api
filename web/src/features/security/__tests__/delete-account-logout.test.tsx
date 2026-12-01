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
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { DeleteAccountDialog } from '../components/dialogs/delete-account-dialog'

const navigateMock = vi.fn()
const getAccountDeletionPrecheckMock = vi.fn()
const sendAccountDeletionCodeMock = vi.fn()
const deleteUserAccountMock = vi.fn()
const verifyMock = vi.fn()
const cancelMock = vi.fn()
const verificationOpenChangeMock = vi.fn()
const verificationOnVerifiedMock = vi.fn()
const runMock = async (task: (signal: AbortSignal) => Promise<unknown>) =>
  task(new AbortController().signal)

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigateMock,
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, unknown>) => {
      if (!opts) return key
      return Object.entries(opts).reduce(
        (acc, [k, v]) => acc.replace(`{{${k}}}`, String(v)),
        key
      )
    },
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
  Trans: ({ i18nKey }: { i18nKey: string }) => <span>{i18nKey}</span>,
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

vi.mock('@/components/confirm-dialog', () => ({
  ConfirmDialog: (props: {
    open: boolean
    title: string
    confirmText: string
    disabled?: boolean
    handleConfirm: () => void | Promise<void>
    children?: ReactNode
  }) =>
    props.open ? (
      <div role='dialog' aria-label={props.title}>
        {props.children}
        <button
          type='button'
          disabled={props.disabled}
          onClick={() => void props.handleConfirm()}
        >
          {props.confirmText}
        </button>
      </div>
    ) : null,
}))

vi.mock('@/features/auth/secure-verification', () => ({
  SecureVerificationDialog: () => null,
}))

vi.mock('@/features/profile/api', () => ({
  getAccountDeletionPrecheck: (...args: unknown[]) =>
    getAccountDeletionPrecheckMock(...args),
  sendAccountDeletionCode: (...args: unknown[]) =>
    sendAccountDeletionCodeMock(...args),
  deleteUserAccount: (...args: unknown[]) => deleteUserAccountMock(...args),
}))

vi.mock('../hooks/use-account-security', () => ({
  useAccountSecurity: () => ({
    pending: false,
    showVerification: false,
    sessionKey: 1,
    cancel: cancelMock,
    verify: verifyMock,
    run: runMock,
    verificationDialogProps: {
      open: false,
      onOpenChange: verificationOpenChangeMock,
      scope: 'account.delete',
      title: 'Delete Account',
      onVerified: verificationOnVerifiedMock,
    },
  }),
}))

describe('DeleteAccountDialog logout cleanup and email cooldown', () => {
  afterEach(() => {
    cleanup()
    vi.useRealTimers()
    vi.clearAllMocks()
  })

  it('starts a 60s cooldown after sending the email confirmation code', async () => {
    vi.useFakeTimers()
    getAccountDeletionPrecheckMock.mockResolvedValue({
      can_delete: true,
      personal_balance_quota: 0,
      personal_balance_usd: '0',
      has_forfeitable_assets: false,
      waiver_required: false,
      has_active_led_team: false,
      team_locked_balance_quota: 0,
      team_locked_balance_usd: '0',
      verification_mode: 'email_code',
      twofa_required: false,
    })
    sendAccountDeletionCodeMock.mockResolvedValue({ success: true })
    const queryClient = new QueryClient()

    render(
      <QueryClientProvider client={queryClient}>
        <DeleteAccountDialog open onOpenChange={vi.fn()} username='alice' />
      </QueryClientProvider>
    )

    await act(async () => {
      await Promise.resolve()
    })

    const sendButton = screen.getByRole('button', { name: 'Send code' })
    expect(sendButton.hasAttribute('disabled')).toBe(false)

    await act(async () => {
      fireEvent.click(sendButton)
      await Promise.resolve()
    })

    expect(sendAccountDeletionCodeMock).toHaveBeenCalledTimes(1)
    const cooldownButton = screen.getByRole('button', {
      name: /Resend \(60s\)/,
    })
    expect(cooldownButton.hasAttribute('disabled')).toBe(true)

    await act(async () => {
      vi.advanceTimersByTime(60_000)
    })

    expect(
      screen.getByRole('button', { name: 'Send code' }).hasAttribute('disabled')
    ).toBe(false)
  })

  it('clears QueryClient cache and replaces history to /sign-in after deletion succeeds', async () => {
    vi.useFakeTimers()
    getAccountDeletionPrecheckMock.mockResolvedValue({
      can_delete: true,
      personal_balance_quota: 0,
      personal_balance_usd: '0',
      has_forfeitable_assets: false,
      waiver_required: false,
      has_active_led_team: false,
      team_locked_balance_quota: 0,
      team_locked_balance_usd: '0',
      verification_mode: 'email_code',
      twofa_required: false,
    })
    verifyMock.mockResolvedValue('proof-token-123')
    deleteUserAccountMock.mockResolvedValue({ success: true })

    const queryClient = new QueryClient()
    queryClient.setQueryData(['profile', 'self'], { id: 1, username: 'alice' })
    const clearSpy = vi.spyOn(queryClient, 'clear')
    const onOpenChange = vi.fn()

    render(
      <QueryClientProvider client={queryClient}>
        <DeleteAccountDialog
          open
          onOpenChange={onOpenChange}
          username='alice'
        />
      </QueryClientProvider>
    )

    await act(async () => {
      vi.advanceTimersByTime(5_000)
    })

    fireEvent.change(screen.getByPlaceholderText('alice'), {
      target: { value: 'alice' },
    })
    fireEvent.change(screen.getByLabelText('Email confirmation code'), {
      target: { value: '123456' },
    })

    const confirmButton = screen.getByRole('button', { name: 'Delete Account' })
    expect(confirmButton.hasAttribute('disabled')).toBe(false)

    await act(async () => {
      fireEvent.click(confirmButton)
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(deleteUserAccountMock).toHaveBeenCalledWith(
      'proof-token-123',
      '123456',
      expect.any(AbortSignal)
    )
    expect(clearSpy).toHaveBeenCalledTimes(1)
    expect(queryClient.getQueryData(['profile', 'self'])).toBeUndefined()
    expect(onOpenChange).toHaveBeenCalledWith(false)
    expect(navigateMock).toHaveBeenCalledWith({ to: '/sign-in', replace: true })
  })

  it('fails closed with a Retry action when precheck fails and renders localized commission statuses and pending negative offset', async () => {
    vi.useFakeTimers()
    getAccountDeletionPrecheckMock
      .mockRejectedValueOnce(new Error('network error'))
      .mockResolvedValueOnce({
        can_delete: true,
        personal_balance_quota: 500000,
        personal_balance_usd: '1.00',
        commissions_by_status: { pending_coverage: '2.50', risk_held: '0.75' },
        pending_negative_usd: '0.40',
        has_forfeitable_assets: true,
        waiver_required: true,
        has_active_led_team: false,
        team_locked_balance_quota: 0,
        team_locked_balance_usd: '0',
        verification_mode: 'email_code',
        twofa_required: false,
      })
    const queryClient = new QueryClient()

    render(
      <QueryClientProvider client={queryClient}>
        <DeleteAccountDialog open onOpenChange={vi.fn()} username='alice' />
      </QueryClientProvider>
    )

    await act(async () => {
      await Promise.resolve()
      vi.advanceTimersByTime(5_000)
    })

    expect(
      screen.getByText(
        'Failed to check account deletion eligibility. Please retry.'
      )
    ).toBeTruthy()
    expect(
      screen
        .getByRole('button', { name: 'Delete Account' })
        .hasAttribute('disabled')
    ).toBe(true)

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
      await Promise.resolve()
    })

    expect(screen.getByText(/Pending coverage: \$2\.50/)).toBeTruthy()
    expect(screen.getByText(/Under review: \$0\.75/)).toBeTruthy()
    expect(screen.getByText(/Pending negative offset: 0\.40 USD/)).toBeTruthy()
  })
})

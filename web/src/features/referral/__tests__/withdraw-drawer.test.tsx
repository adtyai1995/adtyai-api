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
import { AxiosError, AxiosHeaders } from 'axios'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

import { WithdrawDrawer } from '../components/withdraw-drawer'
import type { ReferralProfile } from '../types'

const createReferralWithdrawalMock = vi.fn()
const uploadReferralAssetMock = vi.fn()
const toastErrorMock = vi.fn()
const toastSuccessMock = vi.fn()

vi.mock('../api', () => ({
  createReferralWithdrawal: (...args: unknown[]) =>
    createReferralWithdrawalMock(...args),
  uploadReferralAsset: (...args: unknown[]) => uploadReferralAssetMock(...args),
}))

vi.mock('@/components/ui/sheet', () => ({
  Sheet: ({ open, children }: { open?: boolean; children?: ReactNode }) =>
    open ? <div>{children}</div> : null,
  SheetContent: ({ children }: { children?: ReactNode }) => (
    <div>{children}</div>
  ),
  SheetHeader: ({ children }: { children?: ReactNode }) => (
    <div>{children}</div>
  ),
  SheetTitle: ({ children }: { children?: ReactNode }) => <h2>{children}</h2>,
  SheetDescription: ({ children }: { children?: ReactNode }) => (
    <p>{children}</p>
  ),
}))

vi.mock('@/components/confirm-dialog', () => ({
  ConfirmDialog: ({
    open,
    title,
    desc,
    confirmText,
    handleConfirm,
  }: {
    open?: boolean
    title?: ReactNode
    desc?: ReactNode
    confirmText?: string
    handleConfirm?: () => void
  }) =>
    open ? (
      <div role='alertdialog'>
        <h3>{title}</h3>
        <div>{desc}</div>
        <button type='button' onClick={handleConfirm}>
          {confirmText}
        </button>
      </div>
    ) : null,
}))

vi.mock('@/lib/handle-server-error', () => ({
  handleServerError: vi.fn(),
}))

vi.mock('sonner', () => ({
  toast: {
    success: (...args: unknown[]) => toastSuccessMock(...args),
    error: (...args: unknown[]) => toastErrorMock(...args),
  },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, string | number>) => {
      if (!params) return key
      return Object.entries(params).reduce(
        (acc, [k, v]) => acc.replaceAll(`{{${k}}}`, String(v)),
        key
      )
    },
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

function makeProfile(): ReferralProfile {
  return {
    account: {
      available_amount: 500,
      pending_amount: 0,
      frozen_amount: 0,
      withdrawn_amount: 0,
      total_earned: 500,
    },
    min_withdraw_usd: 10,
    usdt_withdraw_fee: 1,
    cny_rate: '7.20',
    cny_rate_updated_at: 1_700_000_000,
    withdraw_methods: ['balance', 'usdt', 'alipay'],
    withdraw_usdt_networks: ['TRC20'],
  } as unknown as ReferralProfile
}

describe('WithdrawDrawer rate change, 409 rotation, and qrUrl sanitization', () => {
  const initialAuth = useAuthStore.getState().auth
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    useAuthStore.setState({
      auth: { ...initialAuth, user: { id: 7 } as AuthUser },
    })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { id: 0 } },
    })
  })

  afterEach(() => {
    cleanup()
    localStorage.clear()
    useAuthStore.setState({ auth: initialAuth })
    vi.restoreAllMocks()
  })

  it('shows a sub-cent withdrawable balance with its six-decimal commission precision', () => {
    const profile = makeProfile()
    profile.account.available_amount = 0.000001
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={queryClient}>
        <WithdrawDrawer
          open
          onOpenChange={vi.fn()}
          profile={profile}
          onRefreshProfile={vi.fn()}
          onDone={vi.fn()}
        />
      </QueryClientProvider>
    )

    expect(screen.getByText('Withdrawable: $0.000001')).toBeTruthy()
  })

  it('rotates idempotency_key on rate_changed and rejects unsafe uploaded qrUrl values', async () => {
    uploadReferralAssetMock
      .mockResolvedValueOnce('javascript:alert(1)')
      .mockResolvedValueOnce('/api/referral-assets/valid-qr.png?sig=123')

    createReferralWithdrawalMock
      .mockResolvedValueOnce({
        kind: 'rate_changed',
        rate: '7.35',
        cnyAmount: '735.00',
      })
      .mockResolvedValueOnce({ kind: 'ok', withdrawal: { id: 101 } })

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    render(
      <QueryClientProvider client={queryClient}>
        <WithdrawDrawer
          open
          onOpenChange={vi.fn()}
          profile={makeProfile()}
          onRefreshProfile={vi.fn()}
          onDone={vi.fn()}
        />
      </QueryClientProvider>
    )

    fireEvent.click(screen.getByRole('button', { name: 'Alipay' }))
    fireEvent.change(screen.getByLabelText('Amount (USD)'), {
      target: { value: '100' },
    })
    fireEvent.change(screen.getByLabelText('Payee real name'), {
      target: { value: 'Zhang San' },
    })
    fireEvent.change(screen.getByLabelText('Alipay account'), {
      target: { value: '13800138000' },
    })

    // First upload returns unsafe javascript: URL -> blocked, no <img> rendered
    const fileInput = screen.getByLabelText('Payment QR code (optional)')
    const fakeFile = new File(['png'], 'qr.png', { type: 'image/png' })
    fireEvent.change(fileInput, { target: { files: [fakeFile] } })
    await waitFor(() =>
      expect(toastErrorMock).toHaveBeenCalledWith('Invalid payment QR code URL')
    )
    expect(screen.queryByAltText('Payment QR code')).toBeNull()

    // Second upload returns safe asset URL -> rendered
    fireEvent.change(fileInput, { target: { files: [fakeFile] } })
    const previewImg = (await screen.findByAltText(
      'Payment QR code'
    )) as HTMLImageElement
    expect(previewImg.getAttribute('src')).toBe(
      '/api/referral-assets/valid-qr.png?sig=123'
    )

    // Submit -> opens Alipay confirmation dialog -> Confirm
    fireEvent.click(screen.getByRole('button', { name: 'Submit' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Confirm' }))

    await waitFor(() =>
      expect(createReferralWithdrawalMock).toHaveBeenCalledTimes(1)
    )
    const firstCall = createReferralWithdrawalMock.mock.calls[0][0]
    expect(firstCall.expected_cny_rate).toBe('7.20')
    expect(firstCall.qr_image_url).toBe(
      '/api/referral-assets/valid-qr.png?sig=123'
    )

    // Rate change dialog appears -> submit at new rate with a NEW idempotency_key
    fireEvent.click(
      await screen.findByRole('button', { name: 'Submit at the new rate' })
    )
    await waitFor(() =>
      expect(createReferralWithdrawalMock).toHaveBeenCalledTimes(2)
    )
    const secondCall = createReferralWithdrawalMock.mock.calls[1][0]
    expect(secondCall.expected_cny_rate).toBe('7.35')
    expect(secondCall.idempotency_key).not.toBe(firstCall.idempotency_key)
  })

  it('rotates idempotency_key after an HTTP 409 conflict on retry', async () => {
    const conflictErr = new AxiosError(
      'Conflict',
      '409',
      undefined,
      undefined,
      {
        status: 409,
        statusText: 'Conflict',
        headers: new AxiosHeaders(),
        config: { headers: new AxiosHeaders() },
        data: { success: false, message: 'idempotency conflict' },
      }
    )
    createReferralWithdrawalMock
      .mockRejectedValueOnce(conflictErr)
      .mockResolvedValueOnce({ kind: 'ok', withdrawal: { id: 202 } })

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    render(
      <QueryClientProvider client={queryClient}>
        <WithdrawDrawer
          open
          onOpenChange={vi.fn()}
          profile={makeProfile()}
          onRefreshProfile={vi.fn()}
          onDone={vi.fn()}
        />
      </QueryClientProvider>
    )

    fireEvent.change(screen.getByLabelText('Amount (USD)'), {
      target: { value: '25' },
    })

    const submitBtn = screen.getByRole('button', { name: 'Submit' })
    fireEvent.click(submitBtn)
    await waitFor(() =>
      expect(createReferralWithdrawalMock).toHaveBeenCalledTimes(1)
    )
    const key1 = createReferralWithdrawalMock.mock.calls[0][0].idempotency_key

    fireEvent.click(submitBtn)
    await waitFor(() =>
      expect(createReferralWithdrawalMock).toHaveBeenCalledTimes(2)
    )
    const key2 = createReferralWithdrawalMock.mock.calls[1][0].idempotency_key
    expect(key2).not.toBe(key1)
  })

  it('persists idempotency key and recovers accepted balance/alipay withdrawals via by-key', async () => {
    createReferralWithdrawalMock.mockRejectedValueOnce(
      new Error('Network down')
    )
    const getSpy = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { id: 303 } },
    })
    const onDone = vi.fn()
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    const view = render(
      <QueryClientProvider client={queryClient}>
        <WithdrawDrawer
          open
          onOpenChange={vi.fn()}
          profile={makeProfile()}
          onRefreshProfile={vi.fn()}
          onDone={onDone}
        />
      </QueryClientProvider>
    )

    fireEvent.change(screen.getByLabelText('Amount (USD)'), {
      target: { value: '30' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Submit' }))

    await waitFor(() =>
      expect(createReferralWithdrawalMock).toHaveBeenCalledTimes(1)
    )
    const savedKey =
      createReferralWithdrawalMock.mock.calls[0][0].idempotency_key
    expect(
      localStorage.getItem('adty-withdrawal:7:0:/api/user/referral/withdrawals')
    ).toContain(savedKey)

    view.unmount()
    render(
      <QueryClientProvider client={queryClient}>
        <WithdrawDrawer
          open
          onOpenChange={vi.fn()}
          profile={makeProfile()}
          onRefreshProfile={vi.fn()}
          onDone={onDone}
        />
      </QueryClientProvider>
    )

    fireEvent.click(
      await screen.findByRole('button', { name: 'Check previous request' })
    )
    await waitFor(() =>
      expect(getSpy).toHaveBeenCalledWith(
        '/api/user/referral/withdrawals/by-key',
        expect.objectContaining({
          headers: { 'Idempotency-Key': savedKey },
        })
      )
    )
    expect(
      await screen.findByText('Previous request accepted: #303')
    ).toBeTruthy()
    expect(onDone).toHaveBeenCalledTimes(1)
  })
})

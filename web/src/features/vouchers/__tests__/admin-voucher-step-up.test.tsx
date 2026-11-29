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
  within,
} from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { QuickMarginVoucherDialog } from '../quick-margin-voucher-dialog'
import { SiteMarginVoucherPanel } from '../site-margin-voucher-panel'
import { VoucherAdminPanel } from '../voucher-admin-panel'

const {
  requestVerificationMock,
  getAdminVoucherIssuanceMock,
  getAdminVouchersListMock,
  issueAdminVoucherBatchMock,
  saveAdminVoucherIssuanceLimitMock,
  freezeAdminVoucherByIdMock,
  cancelAdminVoucherByIdMock,
} = vi.hoisted(() => ({
  requestVerificationMock: vi.fn(),
  getAdminVoucherIssuanceMock: vi.fn(),
  getAdminVouchersListMock: vi.fn(),
  issueAdminVoucherBatchMock: vi.fn(),
  saveAdminVoucherIssuanceLimitMock: vi.fn(),
  freezeAdminVoucherByIdMock: vi.fn(),
  cancelAdminVoucherByIdMock: vi.fn(),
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

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getAdminVoucherIssuance: (...args: unknown[]) =>
      getAdminVoucherIssuanceMock(...args),
    getAdminVouchersList: (...args: unknown[]) =>
      getAdminVouchersListMock(...args),
    issueAdminVoucherBatch: (...args: unknown[]) =>
      issueAdminVoucherBatchMock(...args),
    saveAdminVoucherIssuanceLimit: (...args: unknown[]) =>
      saveAdminVoucherIssuanceLimitMock(...args),
    freezeAdminVoucherById: (...args: unknown[]) =>
      freezeAdminVoucherByIdMock(...args),
    cancelAdminVoucherById: (...args: unknown[]) =>
      cancelAdminVoucherByIdMock(...args),
  }
})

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

describe('Root voucher issuance step-up (adty.admin.voucher.issue)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getAdminVoucherIssuanceMock.mockResolvedValue({
      limit_usd: '1000.00',
      frozen_usd: '0.00',
      spent_usd: '0.00',
    })
    getAdminVouchersListMock.mockResolvedValue({
      total: 0,
      page: 1,
      page_size: 20,
      items: [],
    })
  })

  afterEach(() => {
    cleanup()
  })

  it('aborts silently and preserves form state when VoucherAdminPanel verification is cancelled, then passes proofToken', async () => {
    requestVerificationMock.mockResolvedValueOnce(null)
    renderWithQuery(<VoucherAdminPanel />)

    const amountInput = screen.getByLabelText('Amount (USD)')
    const reasonInput = screen.getByLabelText('Reason')
    fireEvent.change(amountInput, { target: { value: '25' } })
    fireEvent.change(reasonInput, { target: { value: 'Campaign bonus' } })

    const submitBtn = screen.getByRole('button', { name: 'Issue code' })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.voucher.issue',
          context: {
            action: 'issue',
            purpose: 'main_user',
            amount_usd: '25',
            count: 1,
          },
        })
      )
    })
    expect(issueAdminVoucherBatchMock).not.toHaveBeenCalled()
    expect((amountInput as HTMLInputElement).value).toBe('25')
    expect((reasonInput as HTMLInputElement).value).toBe('Campaign bonus')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-main-voucher',
    })
    issueAdminVoucherBatchMock.mockResolvedValueOnce({
      id: 1,
      code: 'ADTY-MAIN-1',
      code_tail: 'MAIN-1',
      purpose: 'main_user',
      status: 'pending',
      amount_usd: '25.00',
      quota: 12500000,
      count: 1,
    })

    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(issueAdminVoucherBatchMock).toHaveBeenCalledWith(
        expect.objectContaining({
          purpose: 'main_user',
          amount_usd: '25',
          count: 1,
          reason: 'Campaign bonus',
        }),
        'proof-main-voucher'
      )
    })
  })

  it('requires adty.admin.voucher.issue in SiteMarginVoucherPanel and preserves site selection on cancel', async () => {
    const fetchSitesPage = vi.fn().mockResolvedValue({
      total: 1,
      items: [
        {
          id: 42,
          subdomain: 'alpha',
          root_domain: 'example.com',
          host: 'alpha.example.com',
          owner_user_id: 7,
          owner_username: 'owner_alpha',
          status: 'active',
          brand: '{}',
        },
      ],
    })

    renderWithQuery(<SiteMarginVoucherPanel fetchSitesPage={fetchSitesPage} />)

    const siteSelect = await screen.findByLabelText('Target site')
    await waitFor(() => {
      expect(
        within(siteSelect).getByRole('option', { name: /alpha\.example\.com/ })
      ).toBeTruthy()
    })
    fireEvent.change(siteSelect, { target: { value: '42' } })
    fireEvent.change(screen.getByLabelText('Amount (USD)'), {
      target: { value: '100' },
    })
    fireEvent.change(screen.getByLabelText('Reason'), {
      target: { value: 'Wire deposit' },
    })

    requestVerificationMock.mockResolvedValueOnce(null)
    const submitBtn = screen.getByRole('button', {
      name: 'Issue margin recharge code',
    })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.voucher.issue',
          context: {
            action: 'issue',
            purpose: 'site_margin',
            amount_usd: '100',
            count: 1,
            site_id: 42,
          },
          description:
            'Issuing margin recharge codes requires fresh verification.',
        })
      )
    })
    expect(issueAdminVoucherBatchMock).not.toHaveBeenCalled()
    expect((siteSelect as HTMLSelectElement).value).toBe('42')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-margin-panel',
    })
    issueAdminVoucherBatchMock.mockResolvedValueOnce({
      id: 2,
      code: 'ADTY-MGN-1',
      code_tail: 'MGN-1',
      purpose: 'site_margin',
      status: 'pending',
      amount_usd: '100.00',
      quota: 50000000,
      count: 1,
    })

    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(issueAdminVoucherBatchMock).toHaveBeenCalledWith(
        expect.objectContaining({
          purpose: 'site_margin',
          site_id: 42,
          amount_usd: '100',
          reason: 'Wire deposit',
        }),
        'proof-margin-panel'
      )
    })
  })

  it('requires adty.admin.voucher.issue in QuickMarginVoucherDialog and keeps modal open on cancel', async () => {
    const onOpenChange = vi.fn()
    renderWithQuery(
      <QuickMarginVoucherDialog
        siteId={42}
        siteLabel='alpha.example.com'
        ownerLabel='owner_alpha'
        open
        onOpenChange={onOpenChange}
      />
    )

    fireEvent.change(screen.getByLabelText('Amount (USD)'), {
      target: { value: '50' },
    })
    fireEvent.change(screen.getByLabelText('Reason'), {
      target: { value: 'Quick margin topup' },
    })

    requestVerificationMock.mockResolvedValueOnce(null)
    const submitBtn = screen.getByRole('button', {
      name: 'Issue margin recharge code',
    })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.voucher.issue',
          context: {
            action: 'issue',
            purpose: 'site_margin',
            amount_usd: '50',
            count: 1,
            site_id: 42,
          },
          description:
            'Issuing margin recharge codes requires fresh verification.',
        })
      )
    })
    expect(issueAdminVoucherBatchMock).not.toHaveBeenCalled()
    expect(onOpenChange).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-quick-margin',
    })
    issueAdminVoucherBatchMock.mockResolvedValueOnce({
      id: 3,
      code: 'ADTY-QMG-1',
      code_tail: 'QMG-1',
      purpose: 'site_margin',
      status: 'pending',
      amount_usd: '50.00',
      quota: 25000000,
      count: 1,
    })

    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(issueAdminVoucherBatchMock).toHaveBeenCalledWith(
        expect.objectContaining({
          purpose: 'site_margin',
          site_id: 42,
          amount_usd: '50',
          reason: 'Quick margin topup',
        }),
        'proof-quick-margin'
      )
    })
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('requires adty.admin.voucher.issue limit step-up in VoucherAdminPanel', async () => {
    renderWithQuery(<VoucherAdminPanel />)

    const limitInput = screen.getByLabelText('New limit (USD)')
    fireEvent.change(limitInput, { target: { value: ' 2500.00 ' } })

    requestVerificationMock.mockResolvedValueOnce(null)
    const saveBtn = screen.getByRole('button', { name: 'Save' })
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.voucher.issue',
          context: { action: 'limit', limit_usd: '2500.00' },
        })
      )
    })
    expect(saveAdminVoucherIssuanceLimitMock).not.toHaveBeenCalled()
    expect((limitInput as HTMLInputElement).value).toBe(' 2500.00 ')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-voucher-limit',
    })
    saveAdminVoucherIssuanceLimitMock.mockResolvedValueOnce(undefined)
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(saveAdminVoucherIssuanceLimitMock).toHaveBeenCalledWith(
        '2500.00',
        'proof-voucher-limit'
      )
    })
  })

  it('requires adty.admin.voucher.issue freeze and cancel step-up in VoucherAdminPanel', async () => {
    getAdminVouchersListMock.mockResolvedValue({
      total: 1,
      page: 1,
      page_size: 20,
      items: [
        {
          id: 77,
          code_tail: 'ABCD',
          purpose: 'main_user',
          status: 'pending',
          amount_usd: '10.00',
          quota: 5000000,
          source_kind: 'platform',
          source_site_id: 0,
          target_site_id: 0,
          issuer_id: 1,
          redeemer_id: 0,
          inherited_by_main: false,
          trade_no: '',
          created_at: 1750000000,
          redeemed_at: 0,
        },
      ],
    })

    renderWithQuery(<VoucherAdminPanel />)

    const freezeBtn = await screen.findByRole('button', { name: 'Freeze' })
    requestVerificationMock.mockResolvedValueOnce(null)
    fireEvent.click(freezeBtn)
    const freezeConfirmButtons = await screen.findAllByRole('button', {
      name: 'Freeze',
    })
    fireEvent.click(freezeConfirmButtons.at(-1) as HTMLElement)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.voucher.issue',
          context: { action: 'freeze', voucher_id: 77 },
        })
      )
    })
    expect(freezeAdminVoucherByIdMock).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-voucher-freeze',
    })
    freezeAdminVoucherByIdMock.mockResolvedValueOnce(undefined)
    fireEvent.click(freezeBtn)
    const freezeConfirmButtons2 = await screen.findAllByRole('button', {
      name: 'Freeze',
    })
    fireEvent.click(freezeConfirmButtons2.at(-1) as HTMLElement)

    await waitFor(() => {
      expect(freezeAdminVoucherByIdMock).toHaveBeenCalledWith(
        77,
        'proof-voucher-freeze'
      )
    })

    const cancelBtn = screen.getByRole('button', { name: 'Cancel code' })
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-voucher-cancel',
    })
    cancelAdminVoucherByIdMock.mockResolvedValueOnce(undefined)
    fireEvent.click(cancelBtn)
    const cancelConfirmButtons = await screen.findAllByRole('button', {
      name: 'Cancel code',
    })
    fireEvent.click(cancelConfirmButtons.at(-1) as HTMLElement)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.voucher.issue',
          context: { action: 'cancel', voucher_id: 77 },
        })
      )
      expect(cancelAdminVoucherByIdMock).toHaveBeenCalledWith(
        77,
        'proof-voucher-cancel'
      )
    })
  })
})

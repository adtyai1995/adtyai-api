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

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  fetchAdminReferralCommissions,
  releaseAdminReferralCommission,
  voidAdminReferralCommission,
} from '../admin/api'
import { CommissionsPanel } from '../admin/components/commissions-panel'
import { getOwnerSiteReferralCommissions } from '../subsite-admin/api'
import { SiteCommissionsTab } from '../subsite-admin/site-referral-commissions-tab'

const requestVerificationMock = vi.fn()

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: (...args: unknown[]) =>
      requestVerificationMock(...args),
    isActive: false,
    dialogProps: {
      state: { phase: 'idle' },
      onCancel: vi.fn(),
      onSelectInput: vi.fn(),
      onSubmit: vi.fn(),
      onResendEmail: vi.fn(),
    },
  }),
  SecureVerificationDialog: () => null,
}))

vi.mock('../admin/api', async () => {
  const actual =
    await vi.importActual<typeof import('../admin/api')>('../admin/api')
  return {
    ...actual,
    fetchAdminReferralCommissions: vi.fn(),
    releaseAdminReferralCommission: vi.fn(),
    voidAdminReferralCommission: vi.fn(),
  }
})

vi.mock('../subsite-admin/api', async () => {
  const actual = await vi.importActual<typeof import('../subsite-admin/api')>(
    '../subsite-admin/api'
  )
  return {
    ...actual,
    getOwnerSiteReferralCommissions: vi.fn(),
  }
})

vi.mock('@/components/confirm-dialog', () => ({
  ConfirmDialog: ({
    open,
    title,
    desc,
    confirmText,
    handleConfirm,
    children,
  }: {
    open?: boolean
    title?: ReactNode
    desc?: ReactNode
    confirmText?: string
    handleConfirm?: () => void
    children?: ReactNode
  }) =>
    open ? (
      <div role='alertdialog'>
        <h3>{title}</h3>
        <div>{desc}</div>
        {children}
        <button type='button' onClick={handleConfirm}>
          {confirmText}
        </button>
      </div>
    ) : null,
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params
        ? key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) =>
            String(params[name])
          )
        : key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

function renderWithQuery(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>)
}

describe('P1-11 commission closure handling', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    useAuthStore.setState((prev) => ({
      ...prev,
      auth: {
        ...prev.auth,
        accessToken: 'test-token',
        user: {
          id: 1,
          username: 'root',
          display_name: 'Root',
          role: ROLE.SUPER_ADMIN,
          status: 1,
        } as never,
      },
    }))
  })

  afterEach(() => {
    cleanup()
    useAuthStore.getState().auth.reset()
  })

  it.each([
    {
      programKind: 'main_referral' as const,
      base: 0.0001,
      rate: 1,
      amount: 0.000001,
      display: '$0.000001',
    },
    {
      programKind: 'site_invite_closed' as const,
      base: 0.0000001,
      rate: 0.1,
      amount: 0.00000001,
      display: '$0.00000001',
    },
  ])(
    'preserves $programKind commission precision in its table and release confirmation',
    async ({ programKind, base, rate, amount, display }) => {
      vi.mocked(fetchAdminReferralCommissions).mockImplementation(
        async (params) => ({
          page: 1,
          page_size: 20,
          total: params.program_kind === programKind ? 1 : 0,
          items:
            params.program_kind === programKind
              ? [
                  {
                    id: 801,
                    site_id: programKind === 'site_invite_closed' ? 42 : 0,
                    affiliate_id: 12,
                    affiliate_user_id: 21,
                    invitee_user_id: 31,
                    source_trade_no: 'PRECISION-801',
                    base_amount: base,
                    rate,
                    commission_amount: amount,
                    status: 'risk_held' as const,
                    settle_at: 0,
                    created_at: 1_700_000_000,
                  },
                ]
              : [],
        })
      )
      renderWithQuery(
        <CommissionsPanel
          canAdjust
          affiliateFilter={null}
          onClearAffiliateFilter={vi.fn()}
        />
      )
      if (programKind === 'site_invite_closed') {
        fireEvent.click(
          screen.getByRole('button', { name: 'Closed-site invite commissions' })
        )
      }
      await screen.findByText('PRECISION-801')
      expect(screen.getByText(display)).toBeTruthy()
      expect(screen.getByText('$0.00')).toBeTruthy()

      fireEvent.click(screen.getByRole('button', { name: 'Release' }))
      expect((await screen.findByRole('alertdialog')).textContent).toContain(
        display
      )
    }
  )

  it('preserves eight-decimal site commission coverage and its release confirmation', async () => {
    vi.mocked(getOwnerSiteReferralCommissions).mockResolvedValue({
      items: [
        {
          id: 802,
          order_id: 902,
          trade_no: 'PRECISION-802',
          inviter_id: 12,
          inviter_username: 'alice',
          invitee_id: 13,
          invitee_username: 'bob',
          order_amount_usd: '0.0000002',
          rate: '0.1',
          amount_usd: '0.00000002',
          covered_usd: '0.00000001',
          remaining_usd: '0.00000001',
          coverage_status: 'risk_held',
          status: 'risk_held',
          settle_at: 0,
          created_at: 1_700_000_000,
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
    })
    renderWithQuery(
      <SiteCommissionsTab
        affiliateFilter={null}
        onClearAffiliateFilter={vi.fn()}
      />
    )
    await screen.findByText('PRECISION-802')
    expect(screen.getByText('$0.00000002')).toBeTruthy()
    expect(screen.getByText('$0.00000001')).toBeTruthy()
    expect(screen.getByText('Remaining: $0.00000001')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Release' }))
    expect((await screen.findByRole('alertdialog')).textContent).toContain(
      '$0.00000002'
    )
  })

  it('keeps risk_held release and void buttons enabled while subsite is closing', async () => {
    vi.mocked(getOwnerSiteReferralCommissions).mockResolvedValue({
      items: [
        {
          id: 501,
          order_id: 901,
          trade_no: 'ORD-501',
          inviter_id: 12,
          inviter_username: 'alice',
          invitee_id: 13,
          invitee_username: 'bob',
          order_amount_usd: '100',
          rate: '0.1',
          amount_usd: '10',
          covered_usd: '0',
          remaining_usd: '10',
          coverage_status: 'risk_held',
          status: 'risk_held',
          settle_at: 0,
          created_at: 1_700_000_000,
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
    })

    renderWithQuery(
      <SiteCommissionsTab
        closing
        affiliateFilter={null}
        onClearAffiliateFilter={vi.fn()}
      />
    )

    const releaseBtn = (await screen.findByRole('button', {
      name: 'Release',
    })) as HTMLButtonElement
    const voidBtn = screen.getByRole('button', {
      name: 'Void',
    }) as HTMLButtonElement
    expect(releaseBtn.disabled).toBe(false)
    expect(voidBtn.disabled).toBe(false)
  })

  it('supports site_invite_closed view switching, site_id filter, and release/void for risk_held, pending_coverage, and covered rows', async () => {
    vi.mocked(fetchAdminReferralCommissions).mockImplementation(async (p) => {
      if (p.program_kind === 'site_invite_closed') {
        return {
          page: 1,
          page_size: 20,
          total: 3,
          items: [
            {
              id: 701,
              site_id: 42,
              affiliate_id: 0,
              affiliate_user_id: 21,
              affiliate_username: 'inviter_a',
              invitee_user_id: 31,
              invitee_username: 'buyer_a',
              source_type: 'site_invite',
              source_trade_no: 'CLOSED-701',
              base_amount: 100,
              rate: 0.1,
              commission_amount: 10,
              status: 'risk_held',
              settle_at: 0,
              created_at: 1_700_000_000,
            },
            {
              id: 702,
              site_id: 42,
              affiliate_id: 0,
              affiliate_user_id: 22,
              affiliate_username: 'inviter_b',
              invitee_user_id: 32,
              invitee_username: 'buyer_b',
              source_type: 'site_invite',
              source_trade_no: 'CLOSED-702',
              base_amount: 200,
              rate: 0.15,
              commission_amount: 30,
              status: 'pending_coverage',
              settle_at: 0,
              created_at: 1_700_000_100,
            },
            {
              id: 703,
              site_id: 42,
              affiliate_id: 0,
              affiliate_user_id: 23,
              affiliate_username: 'inviter_c',
              invitee_user_id: 33,
              invitee_username: 'buyer_c',
              source_type: 'site_invite',
              source_trade_no: 'CLOSED-703',
              base_amount: 50,
              rate: 0.2,
              commission_amount: 10,
              status: 'covered',
              settle_at: 0,
              available_at: 1_700_500_000,
              created_at: 1_700_000_200,
            },
          ],
        }
      }
      return { page: 1, page_size: 20, total: 0, items: [] }
    })

    renderWithQuery(
      <CommissionsPanel
        canAdjust
        affiliateFilter={null}
        onClearAffiliateFilter={vi.fn()}
      />
    )

    await waitFor(() =>
      expect(fetchAdminReferralCommissions).toHaveBeenCalledWith(
        expect.objectContaining({ program_kind: 'main_referral' })
      )
    )

    fireEvent.click(
      screen.getByRole('button', { name: 'Closed-site invite commissions' })
    )

    expect(await screen.findByText('CLOSED-701')).toBeTruthy()
    expect(screen.getByText('CLOSED-702')).toBeTruthy()
    expect(screen.getByText('CLOSED-703')).toBeTruthy()
    expect(screen.getByText('10%')).toBeTruthy()
    expect(screen.getByText('15%')).toBeTruthy()
    expect(screen.getByText('20%')).toBeTruthy()

    const siteIdInput = screen.getByLabelText('Filter by site ID')
    fireEvent.change(siteIdInput, { target: { value: '42' } })
    await waitFor(() =>
      expect(fetchAdminReferralCommissions).toHaveBeenCalledWith(
        expect.objectContaining({
          program_kind: 'site_invite_closed',
          site_id: 42,
        })
      )
    )

    const releaseButtons = screen.getAllByRole('button', { name: 'Release' })
    const voidButtons = screen.getAllByRole('button', { name: 'Void' })
    expect(releaseButtons).toHaveLength(3)
    expect(voidButtons).toHaveLength(3)

    // Release pending_coverage row #702
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-release-702',
    })
    vi.mocked(releaseAdminReferralCommission).mockResolvedValueOnce(undefined)
    fireEvent.click(releaseButtons[1])

    const dialog = await screen.findByRole('alertdialog')
    fireEvent.change(within(dialog).getByLabelText('Reason (optional)'), {
      target: { value: 'Recovered coverage' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Release' }))

    await waitFor(() =>
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.referral.admin.write',
          context: { action: 'commission.release', target_id: 702 },
        })
      )
    )
    await waitFor(() =>
      expect(releaseAdminReferralCommission).toHaveBeenCalledWith(
        702,
        'Recovered coverage',
        'proof-release-702'
      )
    )

    // Void covered row #703
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-void-703',
    })
    vi.mocked(voidAdminReferralCommission).mockResolvedValueOnce(undefined)
    fireEvent.click(voidButtons[2])

    const voidDialog = await screen.findByRole('alertdialog')
    fireEvent.change(within(voidDialog).getByLabelText('Reason (optional)'), {
      target: { value: 'Closed site settlement write-off' },
    })
    fireEvent.click(within(voidDialog).getByRole('button', { name: 'Void' }))

    await waitFor(() =>
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.referral.admin.write',
          context: { action: 'commission.void', target_id: 703 },
        })
      )
    )
    await waitFor(() =>
      expect(voidAdminReferralCommission).toHaveBeenCalledWith(
        703,
        'Closed site settlement write-off',
        'proof-void-703'
      )
    )
  })
})

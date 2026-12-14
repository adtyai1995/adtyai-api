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

import { PartnerLeadsPanel } from '../components/partner-leads-panel'
import { SiteFundPanel } from '../components/site-fund-panel'
import { SitePartnerReferralCard } from '../components/site-partner-referral-card'
import { SiteTiersPanel } from '../components/site-tiers-panel'
import type {
  AdminSite,
  AdminSitePartnerEarningItem,
  PartnerLeadItem,
  ResellerSettings,
  SiteTier,
} from '../types'

const {
  requestVerificationMock,
  getPartnerLeadsMock,
  approvePartnerLeadMock,
  rejectPartnerLeadMock,
  getResellerSettingsMock,
  getSiteTiersMock,
  saveSiteTierMock,
  createSiteMock,
  getAdminSiteWalletsMock,
  getAdminFundAnomaliesMock,
  getAdminSiteWalletLedgerMock,
  getAdminAnomalyDispositionsMock,
  debitAdminSiteMarginMock,
  getAdminSitePartnerEarningsMock,
  voidAdminPartnerCommissionMock,
  updateSitePartnerReferralMock,
} = vi.hoisted(() => ({
  requestVerificationMock: vi.fn(),
  getPartnerLeadsMock: vi.fn(),
  approvePartnerLeadMock: vi.fn(),
  rejectPartnerLeadMock: vi.fn(),
  getResellerSettingsMock: vi.fn(),
  getSiteTiersMock: vi.fn(),
  saveSiteTierMock: vi.fn(),
  createSiteMock: vi.fn(),
  getAdminSiteWalletsMock: vi.fn(),
  getAdminFundAnomaliesMock: vi.fn(),
  getAdminSiteWalletLedgerMock: vi.fn(),
  getAdminAnomalyDispositionsMock: vi.fn(),
  debitAdminSiteMarginMock: vi.fn(),
  getAdminSitePartnerEarningsMock: vi.fn(),
  voidAdminPartnerCommissionMock: vi.fn(),
  updateSitePartnerReferralMock: vi.fn(),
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
    getPartnerLeads: (...args: unknown[]) => getPartnerLeadsMock(...args),
    approvePartnerLead: (...args: unknown[]) => approvePartnerLeadMock(...args),
    rejectPartnerLead: (...args: unknown[]) => rejectPartnerLeadMock(...args),
    getResellerSettings: (...args: unknown[]) =>
      getResellerSettingsMock(...args),
    getSiteTiers: (...args: unknown[]) => getSiteTiersMock(...args),
    saveSiteTier: (...args: unknown[]) => saveSiteTierMock(...args),
    createSite: (...args: unknown[]) => createSiteMock(...args),
    getAdminSiteWallets: (...args: unknown[]) =>
      getAdminSiteWalletsMock(...args),
    getAdminFundAnomalies: (...args: unknown[]) =>
      getAdminFundAnomaliesMock(...args),
    getAdminSiteWalletLedger: (...args: unknown[]) =>
      getAdminSiteWalletLedgerMock(...args),
    getAdminAnomalyDispositions: (...args: unknown[]) =>
      getAdminAnomalyDispositionsMock(...args),
    debitAdminSiteMargin: (...args: unknown[]) =>
      debitAdminSiteMarginMock(...args),
    getAdminSitePartnerEarnings: (...args: unknown[]) =>
      getAdminSitePartnerEarningsMock(...args),
    voidAdminPartnerCommission: (...args: unknown[]) =>
      voidAdminPartnerCommissionMock(...args),
    updateSitePartnerReferral: (...args: unknown[]) =>
      updateSitePartnerReferralMock(...args),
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

function createTestQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
}

function renderWithQuery(ui: ReactNode) {
  const qc = createTestQueryClient()
  const rendered = render(
    <QueryClientProvider client={qc}>{ui}</QueryClientProvider>
  )
  return {
    ...rendered,
    rerenderWithQuery: (nextUi: ReactNode) =>
      rendered.rerender(
        <QueryClientProvider client={qc}>{nextUi}</QueryClientProvider>
      ),
  }
}

const baseSettings: ResellerSettings = {
  enabled: true,
  root_domains: ['example.com'],
  reserved_subdomains: ['www'],
  unknown_host_mode: 'reject',
  markup_increase_delay_hours: 0,
  settle_hour: 0,
  freeze_days: 7,
  close_notice_days: 7,
  site_login_only: true,
  custom_domain_enabled: false,
  sender_domain_enabled: false,
  domain_automation_enabled: false,
  aliyun_domain: '',
  domain_mainland_target: '',
  aliyun_access_key_id: '',
  aliyun_access_key_Secret: '',
  self_use_check_enabled: false,
  migration_check_enabled: false,
  fingerprint_window_days: 30,
  customer_lookup_per_hour: 60,
  max_custom_domains_per_site: 2,
  custom_domain_creates_per_hour: 5,
  visibility: null,
  cloudflare_apiToken: '',
  cloudflare_zone_id: '',
  cloudflare_account_id: '',
  cname_target: '',
  fallback_origin: '',
  turnstile_widgets: null,
  turnstile_widget_secret: null,
  cloudflare_token_configured: false,
  turnstile_secret_configured: null,
  cloudflare_configured: false,
  resend_configured: false,
  money_configured: true,
  tier_configured: true,
  site_customer_terms_version: 3,
}

const baseSite: AdminSite = {
  id: 42,
  subdomain: 'alpha',
  root_domain: 'example.com',
  host: 'alpha.example.com',
  owner_user_id: 7,
  owner_username: 'owner_alpha',
  status: 'active',
  cost_factor: '0.8',
  tier_cost_factor: null,
  tier_month: '',
  visibility: '{}',
  brand: '{}',
  contact_info: '',
  opened_by: 'admin',
  review_note: '',
  close_requested_at: 0,
  close_execute_at: 0,
  close_transfer_to: 0,
  close_claw_back: false,
  close_reason: '',
  closed_at: 0,
  customers: 0,
  created_at: 1_750_000_000,
  updated_at: 1_750_000_000,
  partner_code: 'PARTNER42',
  referrer_site_id: 11,
  referrer_site_subdomain: 'upstream',
  referrer_rate: null,
  effective_referrer_rate: '2.5',
  effective_referrer_rate_source: 'tier',
  referrer_bound_at: 1_750_000_100,
}

const registrationLead: PartnerLeadItem = {
  id: 101,
  referrer_site_id: 11,
  referral_code: 'PTN_UP11',
  referrer_site_subdomain: 'upstream',
  referrer_site_name: 'Upstream Cloud',
  contact_name: 'Alice Chen',
  contact_channel: 'telegram',
  contact_value: '@alice_partner',
  estimated_volume: '$5,000/mo',
  note: 'Enterprise AI reseller',
  owner_username: 'alice_owner',
  owner_email: 'alice@partner.example.com',
  owner_display_name: 'Alice Owner',
  desired_site_name: 'Alice AI',
  desired_subdomain: 'alice-ai',
  has_registration_info: true,
  same_source_risk: true,
  same_source_reasons: ['same_ip', 'same_email'],
  status: 'pending',
  opened_site_id: 0,
  reviewed_by: 0,
  reviewed_at: 0,
  review_note: '',
  created_at: 1_750_100_000,
}

const legacyLead: PartnerLeadItem = {
  id: 102,
  referrer_site_id: 0,
  referral_code: '',
  contact_name: 'Legacy Partner',
  contact_channel: 'email',
  contact_value: 'legacy@example.com',
  estimated_volume: '$2,000/mo',
  note: 'Legacy inquiry before v2 registration form',
  has_registration_info: false,
  same_source_risk: false,
  same_source_reasons: [],
  status: 'pending',
  opened_site_id: 0,
  reviewed_by: 0,
  reviewed_at: 0,
  review_note: '',
  created_at: 1_750_050_000,
}

const starterTier: SiteTier = {
  code: 'starter',
  name: 'Starter',
  min_effective_users: 0,
  min_principal_usd: '0',
  min_consumption_usd: '0',
  cost_factor: '0.95',
  deposit_usd: '0',
  partner_referral_rate: '1',
  enabled: true,
  sort_order: 1,
}

const proTier: SiteTier = {
  code: 'pro',
  name: 'Pro',
  min_effective_users: 0,
  min_principal_usd: '1000',
  min_consumption_usd: '0',
  cost_factor: '0.85',
  deposit_usd: '200',
  partner_referral_rate: null,
  enabled: true,
  sort_order: 2,
}

const partnerEarningsFixture: AdminSitePartnerEarningItem[] = [
  {
    id: 501,
    hour_slot: '2026-12-01T10',
    referrer_site_id: 42,
    referred_site_id: 88,
    referrer_site_subdomain: 'alpha',
    referred_site_subdomain: 'beta',
    supply_net_usd: '100',
    rate_percent: '5',
    gross_commission_usd: '5',
    offset_applied_usd: '0',
    credited_usd: '0',
    pending_net_usd: '5',
    status: 'pending',
    available_at: 1_750_500_000,
    settled_at: 0,
    created_at: 1_750_100_000,
  },
  {
    id: 502,
    hour_slot: '2026-11-30T09',
    referrer_site_id: 42,
    referred_site_id: 89,
    referrer_site_subdomain: 'alpha',
    referred_site_subdomain: 'gamma',
    supply_net_usd: '200',
    rate_percent: '5',
    gross_commission_usd: '10',
    offset_applied_usd: '0',
    credited_usd: '10',
    pending_net_usd: '0',
    status: 'settled',
    available_at: 1_750_400_000,
    settled_at: 1_750_400_100,
    created_at: 1_750_000_000,
  },
]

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
  getResellerSettingsMock.mockResolvedValue(baseSettings)
  getSiteTiersMock.mockResolvedValue([starterTier, proTier])
  getPartnerLeadsMock.mockResolvedValue({
    items: [registrationLead],
    total: 1,
  })
  getAdminSiteWalletsMock.mockResolvedValue([
    {
      id: 10,
      kind: 'margin',
      balance: '500',
      frozen_usd: '120',
      excess_frozen_usd: '30',
      cycle_tier_usd: '400',
      cycle_used_usd: '50',
    },
  ])
  getAdminFundAnomaliesMock.mockResolvedValue(['partner_payout_overlap'])
  getAdminSiteWalletLedgerMock.mockResolvedValue({ items: [], total: 0 })
  getAdminAnomalyDispositionsMock.mockResolvedValue({ items: [], total: 0 })
  getAdminSitePartnerEarningsMock.mockResolvedValue({
    items: partnerEarningsFixture,
    total: partnerEarningsFixture.length,
  })
})

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
})

describe('PartnerLeadsPanel', () => {
  it('displays applicant username, email, and suspected self-referral risk badges', async () => {
    renderWithQuery(<PartnerLeadsPanel onOpened={vi.fn()} />)

    expect(await screen.findByText('alice_owner')).toBeTruthy()
    expect(screen.getByText('alice@partner.example.com')).toBeTruthy()
    expect(screen.getByText('Suspected self-referral')).toBeTruthy()
    expect(screen.getByText('Same IP')).toBeTruthy()
    expect(screen.getByText('Same email')).toBeTruthy()
  })

  it('opens one-click approval dialog, verifies with partner_lead_approve scope and full context, and calls approvePartnerLead', async () => {
    const onOpened = vi.fn()
    renderWithQuery(<PartnerLeadsPanel onOpened={onOpened} />)

    const approveTrigger = await screen.findByRole('button', {
      name: 'Approve & Open Site',
    })
    fireEvent.click(approveTrigger)

    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByText('Approve & open site for application #101')
    ).toBeTruthy()
    expect(within(dialog).queryByText('Open a reseller site')).toBeNull()

    const subdomainInput = within(dialog).getByLabelText('Subdomain')
    expect((subdomainInput as HTMLInputElement).value).toBe('alice-ai')
    fireEvent.change(subdomainInput, { target: { value: 'beta-shop' } })

    const rateInput = within(dialog).getByLabelText(
      'Partner referral rate override (%)'
    )
    fireEvent.change(rateInput, { target: { value: '8.50' } })

    const marginInput = within(dialog).getByLabelText(
      'Initial margin credit (USD, optional)'
    )
    fireEvent.change(marginInput, { target: { value: '200.00' } })

    const noteInput = within(dialog).getByLabelText(
      'Review note (optional)'
    ) as HTMLTextAreaElement
    // The step-up context accepts at most 1000 characters for the review note.
    expect(noteInput.maxLength).toBe(1000)
    fireEvent.change(noteInput, { target: { value: 'Verified via call' } })

    const confirmBtn = within(dialog).getByRole('button', {
      name: 'Confirm and open site',
    })

    requestVerificationMock.mockResolvedValueOnce(null)
    fireEvent.click(confirmBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.partner_lead_approve',
          context: {
            lead_id: 101,
            subdomain: 'beta-shop',
            root_domain: 'example.com',
            referrer_rate: '8.5',
            initial_margin_usd: '200',
            review_note: 'Verified via call',
            idempotency_key: expect.stringMatching(/^lead-approve-/),
          },
        })
      )
    })
    const firstVerifyCall = requestVerificationMock.mock.calls.at(0)?.at(0) as
      | { context?: Record<string, unknown> }
      | undefined
    expect(firstVerifyCall?.context).not.toHaveProperty('clear_subdomain')
    expect(firstVerifyCall?.context).not.toHaveProperty('skip_referrer')
    const expectedIdempotencyKey = String(
      firstVerifyCall?.context?.idempotency_key ?? ''
    )
    expect(approvePartnerLeadMock).not.toHaveBeenCalled()
    expect(onOpened).not.toHaveBeenCalled()
    expect((subdomainInput as HTMLInputElement).value).toBe('beta-shop')

    const openedSite: AdminSite = {
      ...baseSite,
      id: 105,
      subdomain: 'beta-shop',
      host: 'beta-shop.example.com',
      owner_username: 'alice_owner',
    }
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-lead-approve-101',
    })
    approvePartnerLeadMock.mockResolvedValueOnce(openedSite)
    fireEvent.click(confirmBtn)

    await waitFor(() => {
      expect(approvePartnerLeadMock).toHaveBeenCalledWith(
        101,
        {
          subdomain: 'beta-shop',
          root_domain: 'example.com',
          referrer_rate: '8.5',
          initial_margin_usd: '200',
          review_note: 'Verified via call',
        },
        expectedIdempotencyKey,
        'proof-lead-approve-101'
      )
    })
    expect(onOpened).toHaveBeenCalledWith(openedSite)
  })

  it('sends clear_subdomain and skip_referrer in both verification context and approval payload when cleared and checked', async () => {
    const onOpened = vi.fn()
    renderWithQuery(<PartnerLeadsPanel onOpened={onOpened} />)

    fireEvent.click(
      await screen.findByRole('button', { name: 'Approve & Open Site' })
    )
    const dialog = await screen.findByRole('dialog')

    const subdomainInput = within(dialog).getByLabelText('Subdomain')
    fireEvent.change(subdomainInput, { target: { value: '   ' } })

    const rateInput = within(dialog).getByLabelText(
      'Partner referral rate override (%)'
    ) as HTMLInputElement
    fireEvent.change(rateInput, { target: { value: '12.5' } })
    expect(rateInput.disabled).toBe(false)

    const skipReferrerCheckbox = within(dialog).getByRole('checkbox', {
      name: 'Skip binding referrer site (open without partner referral)',
    })
    fireEvent.click(skipReferrerCheckbox)
    expect(rateInput.disabled).toBe(true)

    const openedSite: AdminSite = {
      ...baseSite,
      id: 106,
      subdomain: 's12345678',
      host: 's12345678.example.com',
      owner_username: 'alice_owner',
    }
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-lead-clear-skip',
    })
    approvePartnerLeadMock.mockResolvedValueOnce(openedSite)

    fireEvent.click(
      within(dialog).getByRole('button', { name: 'Confirm and open site' })
    )

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.partner_lead_approve',
          context: {
            lead_id: 101,
            clear_subdomain: true,
            root_domain: 'example.com',
            skip_referrer: true,
            idempotency_key: expect.stringMatching(/^lead-approve-/),
          },
        })
      )
    })
    const verifyCall = requestVerificationMock.mock.calls.at(0)?.at(0) as
      | { context?: Record<string, unknown> }
      | undefined
    expect(verifyCall?.context).not.toHaveProperty('subdomain')
    expect(verifyCall?.context).not.toHaveProperty('referrer_rate')

    await waitFor(() => {
      expect(approvePartnerLeadMock).toHaveBeenCalledWith(
        101,
        {
          clear_subdomain: true,
          root_domain: 'example.com',
          skip_referrer: true,
        },
        String(verifyCall?.context?.idempotency_key ?? ''),
        'proof-lead-clear-skip'
      )
    })
    expect(onOpened).toHaveBeenCalledWith(openedSite)
  })

  it('shows email delivery warning under review note in the reject dialog', async () => {
    renderWithQuery(<PartnerLeadsPanel onOpened={vi.fn()} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Reject' }))
    const dialog = await screen.findByRole('dialog')

    expect(
      within(dialog).getByText(
        'This note will be included in the rejection email sent to the applicant.'
      )
    ).toBeTruthy()
  })

  it('falls back to legacy OpenSiteDialog when lead has no registration info', async () => {
    getPartnerLeadsMock.mockResolvedValueOnce({
      items: [legacyLead],
      total: 1,
    })
    renderWithQuery(<PartnerLeadsPanel onOpened={vi.fn()} />)

    const approveTrigger = await screen.findByRole('button', {
      name: 'Approve & Open Site',
    })
    fireEvent.click(approveTrigger)

    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('Open a reseller site')).toBeTruthy()
    expect(
      within(dialog).getByText(
        'Approving partner application #102 for Legacy Partner.'
      )
    ).toBeTruthy()
    expect(within(dialog).getByLabelText(/Owner username/)).toBeTruthy()
    expect(within(dialog).getByLabelText(/Owner password/)).toBeTruthy()
    expect(
      within(dialog).queryByText('Approve & open site for application #102')
    ).toBeNull()
    expect(approvePartnerLeadMock).not.toHaveBeenCalled()
  })
})

describe('SiteFundPanel direct margin debit', () => {
  it('displays available deductible margin balance and partner_payout_overlap anomaly label', async () => {
    renderWithQuery(<SiteFundPanel siteId={42} siteStatus='active' />)

    expect(await screen.findByText('350 USD')).toBeTruthy()
    expect(screen.getByText(/Available deductible margin/)).toBeTruthy()
    expect(
      await screen.findByText('Partner payout account overlap')
    ).toBeTruthy()
  })

  it('blocks debit submission when reason is empty or amount exceeds available margin', async () => {
    renderWithQuery(<SiteFundPanel siteId={42} siteStatus='active' />)

    expect(await screen.findByText('350 USD')).toBeTruthy()

    const amountInput = screen.getByLabelText('Debit amount (USD)')
    const reasonInput = screen.getByLabelText('Debit reason')
    const submitBtn = screen.getByRole('button', {
      name: 'Debit margin directly',
    })

    fireEvent.change(amountInput, { target: { value: '100' } })
    fireEvent.change(reasonInput, { target: { value: '   ' } })
    expect((submitBtn as HTMLButtonElement).disabled).toBe(true)
    expect(
      screen.queryByText('Amount exceeds available deductible margin')
    ).toBeNull()

    fireEvent.change(amountInput, { target: { value: '350.01' } })
    fireEvent.change(reasonInput, { target: { value: 'Breach penalty' } })

    expect(
      screen.getByText('Amount exceeds available deductible margin')
    ).toBeTruthy()
    expect(amountInput.getAttribute('aria-invalid')).toBe('true')
    expect((submitBtn as HTMLButtonElement).disabled).toBe(true)

    fireEvent.click(submitBtn)
    expect(requestVerificationMock).not.toHaveBeenCalled()
    expect(debitAdminSiteMarginMock).not.toHaveBeenCalled()
  })

  it('requires adty.admin.site_margin_debit verification and calls debitAdminSiteMargin with idempotency key and proof token', async () => {
    renderWithQuery(<SiteFundPanel siteId={42} siteStatus='active' />)

    expect(await screen.findByText('350 USD')).toBeTruthy()

    const amountInput = screen.getByLabelText('Debit amount (USD)')
    const reasonInput = screen.getByLabelText('Debit reason')
    const submitBtn = screen.getByRole('button', {
      name: 'Debit margin directly',
    })

    fireEvent.change(amountInput, { target: { value: '150.00' } })
    fireEvent.change(reasonInput, {
      target: { value: '  Contract breach deduction  ' },
    })
    expect((submitBtn as HTMLButtonElement).disabled).toBe(false)

    requestVerificationMock.mockResolvedValueOnce(null)
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site_margin_debit',
          context: {
            site_id: 42,
            amount_usd: '150',
            reason: 'Contract breach deduction',
            idempotency_key: expect.stringMatching(/^margin-debit-/),
          },
        })
      )
    })
    expect(debitAdminSiteMarginMock).not.toHaveBeenCalled()

    const firstVerifyCall = requestVerificationMock.mock.calls.at(0)?.at(0) as
      | { context?: { idempotency_key?: string } }
      | undefined
    const expectedIdempotencyKey = firstVerifyCall?.context?.idempotency_key
    expect(expectedIdempotencyKey).toMatch(/^margin-debit-/)

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-margin-debit-42',
    })
    debitAdminSiteMarginMock.mockResolvedValueOnce({
      debited: true,
      ledger_id: 901,
      balance: '350',
      balance_before: '500',
      balance_after: '350',
    })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(debitAdminSiteMarginMock).toHaveBeenCalledWith(
        42,
        {
          amount_usd: '150',
          reason: 'Contract breach deduction',
        },
        expectedIdempotencyKey,
        'proof-margin-debit-42'
      )
    })
  })
})

describe('SiteTiersPanel', () => {
  it('displays default starter tier label for 0/0 thresholds and partner referral rates in table', async () => {
    renderWithQuery(<SiteTiersPanel />)

    const starterCell = await screen.findByText('Starter')
    const starterRow = starterCell.closest('tr')
    expect(starterRow).not.toBeNull()
    if (starterRow) {
      expect(
        within(starterRow).getByText('Default starter tier (instant on open)')
      ).toBeTruthy()
      expect(within(starterRow).getByText('1%')).toBeTruthy()
    }

    const proCell = screen.getByText('Pro')
    const proRow = proCell.closest('tr')
    expect(proRow).not.toBeNull()
    if (proRow) {
      expect(
        within(proRow).queryByText('Default starter tier (instant on open)')
      ).toBeNull()
      expect(within(proRow).getByText('Global default')).toBeTruthy()
    }
  })

  it('validates and submits partner_referral_rate when creating a new level', async () => {
    renderWithQuery(<SiteTiersPanel />)

    fireEvent.click(await screen.findByRole('button', { name: 'Add level' }))

    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Level code'), {
      target: { value: 'vip' },
    })
    fireEvent.change(within(dialog).getByLabelText('Level name'), {
      target: { value: 'VIP' },
    })
    fireEvent.change(
      within(dialog).getByLabelText(
        'Supply discount (required, greater than 0)'
      ),
      { target: { value: '0.75' } }
    )

    const rateInput = within(dialog).getByLabelText('Partner referral rate (%)')
    const saveBtn = within(dialog).getByRole('button', { name: 'Save' })

    fireEvent.change(rateInput, { target: { value: '55' } })
    expect(
      within(dialog).getByText(
        'Partner referral rate must be between 0% and 50%'
      )
    ).toBeTruthy()
    expect((saveBtn as HTMLButtonElement).disabled).toBe(true)

    fireEvent.change(rateInput, { target: { value: '2.5' } })
    expect((saveBtn as HTMLButtonElement).disabled).toBe(false)

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-tier-vip',
    })
    saveSiteTierMock.mockResolvedValueOnce([starterTier, proTier])
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site.lifecycle',
          context: { site_id: 0, action: 'tiers_update' },
        })
      )
    })
    await waitFor(() => {
      expect(saveSiteTierMock).toHaveBeenCalledWith(
        expect.objectContaining({
          code: 'vip',
          name: 'VIP',
          cost_factor: '0.75',
          partner_referral_rate: '2.5',
        }),
        true,
        'proof-tier-vip'
      )
    })
  })

  it.each([
    [
      'Minimum customer net top-up principal (USD)',
      '1000000000000',
      '999999999999.99999999',
      'min_principal_usd',
    ],
    [
      'Owner margin requirement (USD)',
      '1.000000001',
      '0.00000001',
      'deposit_usd',
    ],
    [
      'Supply discount (required, greater than 0)',
      '10000',
      '9999.999999',
      'cost_factor',
    ],
    [
      'Supply discount (required, greater than 0)',
      '0.1234567',
      '0.000001',
      'cost_factor',
    ],
  ])(
    'rejects %s = %s before verification and saves the valid boundary',
    async (label, invalid, valid, key) => {
      renderWithQuery(<SiteTiersPanel />)
      const row = await screen.findByRole('row', { name: /Pro/ })
      fireEvent.click(within(row).getByRole('button', { name: 'Edit' }))

      const dialog = within(await screen.findByRole('dialog'))
      const input = dialog.getByLabelText(label)
      const save = dialog.getByRole('button', {
        name: 'Save',
      }) as HTMLButtonElement
      fireEvent.change(input, { target: { value: invalid } })
      expect(save.disabled).toBe(true)
      expect(input.getAttribute('aria-invalid')).toBe('true')
      fireEvent.click(save)
      expect(requestVerificationMock).not.toHaveBeenCalled()
      expect(saveSiteTierMock).not.toHaveBeenCalled()

      fireEvent.change(input, { target: { value: valid } })
      expect(save.disabled).toBe(false)
      requestVerificationMock.mockResolvedValueOnce({
        proof_token: 'proof-boundary',
      })
      saveSiteTierMock.mockResolvedValueOnce([starterTier, proTier])
      fireEvent.click(save)
      await waitFor(() => {
        expect(saveSiteTierMock).toHaveBeenCalledWith(
          expect.objectContaining({ [key]: valid }),
          false,
          'proof-boundary'
        )
      })
    }
  )

  it('loads and updates partner_referral_rate when editing an existing level', async () => {
    renderWithQuery(<SiteTiersPanel />)

    const proCell = await screen.findByText('Pro')
    const proRow = proCell.closest('tr')
    expect(proRow).not.toBeNull()
    if (proRow) {
      fireEvent.click(within(proRow).getByRole('button', { name: 'Edit' }))
    }

    const dialog = await screen.findByRole('dialog')
    const rateInput = within(dialog).getByLabelText('Partner referral rate (%)')
    expect((rateInput as HTMLInputElement).value).toBe('')

    fireEvent.change(rateInput, { target: { value: '3.25' } })
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-tier-pro-edit',
    })
    saveSiteTierMock.mockResolvedValueOnce([starterTier, proTier])

    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(saveSiteTierMock).toHaveBeenCalledWith(
        expect.objectContaining({
          code: 'pro',
          name: 'Pro',
          cost_factor: '0.85',
          partner_referral_rate: '3.25',
        }),
        false,
        'proof-tier-pro-edit'
      )
    })
  })
})

describe('SitePartnerReferralCard', () => {
  it('displays effective_referrer_rate along with Site level and Site override badges', () => {
    const { rerenderWithQuery } = renderWithQuery(
      <SitePartnerReferralCard
        site={{
          ...baseSite,
          referrer_rate: null,
          effective_referrer_rate: '2.5',
          effective_referrer_rate_source: 'tier',
        }}
        isRoot
      />
    )

    expect(screen.getByText('2.5%')).toBeTruthy()
    expect(screen.getByText('Site level')).toBeTruthy()

    rerenderWithQuery(
      <SitePartnerReferralCard
        site={{
          ...baseSite,
          referrer_rate: '7.5',
          effective_referrer_rate: '7.5',
          effective_referrer_rate_source: 'site_override',
        }}
        isRoot
      />
    )

    expect(screen.getByText('7.5%')).toBeTruthy()
    expect(screen.getByText('Site override')).toBeTruthy()
  })

  it('shows the retained level and lets Root resume the current referral policy after verification', async () => {
    const site = {
      ...baseSite,
      referrer_inheritance_basis: {
        source: 'tier',
        tier_code: 'legacy-gold',
        reason: 'tier_disabled',
      } as const,
    }
    renderWithQuery(<SitePartnerReferralCard site={site} isRoot />)

    expect(screen.getByText('Retained level: legacy-gold')).toBeTruthy()
    expect(screen.queryByText('Site override')).toBeNull()
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-resume-policy',
    })
    updateSitePartnerReferralMock.mockResolvedValueOnce(baseSite)
    fireEvent.click(
      screen.getByRole('button', { name: 'Follow current policy' })
    )

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.site_partner_referral.update',
          context: { site_id: 42, clear_rate: true },
        })
      )
      expect(updateSitePartnerReferralMock).toHaveBeenCalledWith(
        42,
        { clear_rate: true },
        'proof-resume-policy'
      )
    })
  })

  it('loads partner commission records and voids a pending row after reason and step-up verification', async () => {
    renderWithQuery(<SitePartnerReferralCard site={baseSite} isRoot />)

    expect(await screen.findByText('2026-12-01T10')).toBeTruthy()
    expect(screen.getByText('2026-11-30T09')).toBeTruthy()
    // NEW-P2-14: offset_applied_usd, credited_usd, and pending_net_usd columns must render.
    expect(
      screen.getByRole('columnheader', { name: 'Offset applied' })
    ).toBeTruthy()
    expect(screen.getByRole('columnheader', { name: 'Credited' })).toBeTruthy()
    expect(
      screen.getByRole('columnheader', { name: 'Pending net' })
    ).toBeTruthy()
    expect(getAdminSitePartnerEarningsMock).toHaveBeenCalledWith(
      42,
      'referrer',
      1,
      10
    )

    const voidButtons = screen.getAllByRole('button', { name: 'Void' })
    expect(voidButtons).toHaveLength(1)
    const pendingVoidBtn = voidButtons.at(0)
    expect(pendingVoidBtn).toBeDefined()
    if (pendingVoidBtn) {
      fireEvent.click(pendingVoidBtn)
    }

    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByText('Void frozen partner commission #501')
    ).toBeTruthy()
    expect(within(dialog).getByText(/Pending net.*Gross/i)).toBeTruthy()

    const confirmVoidBtn = within(dialog).getByRole('button', {
      name: 'Confirm void',
    })
    expect((confirmVoidBtn as HTMLButtonElement).disabled).toBe(true)

    const reasonInput = within(dialog).getByLabelText(/Void reason/)
    fireEvent.change(reasonInput, {
      target: { value: 'Confirmed self-referral abuse' },
    })
    expect((confirmVoidBtn as HTMLButtonElement).disabled).toBe(false)

    requestVerificationMock.mockResolvedValueOnce(null)
    fireEvent.click(confirmVoidBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.pricing_policy',
          context: {
            action: 'partner_commission_void',
            target_id: 501,
          },
        })
      )
    })
    expect(voidAdminPartnerCommissionMock).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-void-501',
    })
    voidAdminPartnerCommissionMock.mockResolvedValueOnce({
      id: 501,
      status: 'void',
    })
    fireEvent.click(confirmVoidBtn)

    await waitFor(() => {
      expect(voidAdminPartnerCommissionMock).toHaveBeenCalledWith(
        501,
        'Confirmed self-referral abuse',
        'proof-void-501'
      )
    })
  })

  it('forwards void_pending: true in verification context and updateSitePartnerReferral when checked in stop dialog', async () => {
    renderWithQuery(<SitePartnerReferralCard site={baseSite} isRoot />)

    fireEvent.click(
      screen.getByRole('button', { name: 'Stop Referral Payout' })
    )

    const dialog = await screen.findByRole('dialog')
    const confirmStopBtn = within(dialog).getByRole('button', {
      name: 'Confirm stop payout',
    })
    expect((confirmStopBtn as HTMLButtonElement).disabled).toBe(true)

    const reasonInput = within(dialog).getByLabelText(/Reason/)
    fireEvent.change(reasonInput, {
      target: { value: 'Self-referral policy violation' },
    })

    const voidPendingCheckbox = within(dialog).getByRole('checkbox', {
      name: 'Also void all frozen (unreleased) partner commissions for this site',
    })
    fireEvent.click(voidPendingCheckbox)
    expect((confirmStopBtn as HTMLButtonElement).disabled).toBe(false)

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-stop-void-pending',
    })
    updateSitePartnerReferralMock.mockResolvedValueOnce({
      ...baseSite,
      referrer_stopped_at: 1_750_200_000,
      referrer_stop_reason: 'Self-referral policy violation',
    })
    fireEvent.click(confirmStopBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.site_partner_referral.update',
          context: {
            site_id: 42,
            stop: true,
            reason: 'Self-referral policy violation',
            void_pending: true,
          },
        })
      )
    })
    await waitFor(() => {
      expect(updateSitePartnerReferralMock).toHaveBeenCalledWith(
        42,
        {
          stop: true,
          reason: 'Self-referral policy violation',
          void_pending: true,
        },
        'proof-stop-void-pending'
      )
    })
  })

  it('resets page synchronously to 1 when switching commission role without fetching stale page 2', async () => {
    getAdminSitePartnerEarningsMock.mockResolvedValue({
      items: partnerEarningsFixture,
      total: 25,
    })

    renderWithQuery(<SitePartnerReferralCard site={baseSite} isRoot />)

    expect(await screen.findByText('2026-12-01T10')).toBeTruthy()
    expect(getAdminSitePartnerEarningsMock).toHaveBeenCalledWith(
      42,
      'referrer',
      1,
      10
    )

    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    await waitFor(() => {
      expect(getAdminSitePartnerEarningsMock).toHaveBeenCalledWith(
        42,
        'referrer',
        2,
        10
      )
    })

    getAdminSitePartnerEarningsMock.mockClear()
    fireEvent.click(screen.getByRole('button', { name: 'As referred site' }))

    await waitFor(() => {
      expect(getAdminSitePartnerEarningsMock).toHaveBeenCalledWith(
        42,
        'referred',
        1,
        10
      )
    })
    expect(getAdminSitePartnerEarningsMock).not.toHaveBeenCalledWith(
      42,
      'referred',
      2,
      10
    )
  })

  it('rejects partner referral rates with more than 6 decimal places', () => {
    renderWithQuery(<SitePartnerReferralCard site={baseSite} isRoot />)

    const rateInput = screen.getByLabelText('Update Rate (%)')
    const updateBtn = screen.getByRole('button', {
      name: 'Update Rate',
    }) as HTMLButtonElement

    fireEvent.change(rateInput, { target: { value: '5.1234567' } })
    expect(
      screen.getByText(
        'Partner referral rate can have at most 6 decimal places'
      )
    ).toBeTruthy()
    expect(rateInput.getAttribute('aria-invalid')).toBe('true')
    expect(updateBtn.disabled).toBe(true)

    fireEvent.change(rateInput, { target: { value: '5.123456' } })
    expect(
      screen.queryByText(
        'Partner referral rate can have at most 6 decimal places'
      )
    ).toBeNull()
    expect(rateInput.getAttribute('aria-invalid')).toBe('false')
    expect(updateBtn.disabled).toBe(false)
  })
})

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
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { CloseSiteDialog } from '../components/close-site-dialog'
import { OpenSiteDialog } from '../components/open-site-dialog'
import { ReviewsPanel } from '../components/reviews-panel'
import { SettingsPanel } from '../components/settings-panel'
import { SiteBasicBrandForm } from '../components/site-basic-brand-form'
import { SiteBusinessStatsCard } from '../components/site-detail-business-cards'
import { SiteDomainsCard } from '../components/site-detail-domains-card'
import { SiteDetailPage } from '../components/site-detail-page'
import { SiteMarginPoliciesCard } from '../components/site-detail-pricing-cards'
import { SiteTierControl } from '../components/site-tier-control'
import { SiteTiersPanel } from '../components/site-tiers-panel'
import { SitesPanel } from '../components/sites-panel'
import { WithdrawRulesPanel } from '../components/withdraw-rules-panel'
import type { AdminSite, ResellerSettings, SiteStatsResponse } from '../types'

const {
  requestVerificationMock,
  createSiteMock,
  setSiteStatusMock,
  deleteSiteMock,
  reviewSiteMock,
  resumeSiteSettlementMock,
  saveSiteTierMock,
  setSiteTierAssignmentMock,
  adjustAdminSiteTierPrincipalMock,
  saveAdminSiteCommissionMarginMock,
  saveResellerSettingsMock,
  saveAdminWithdrawRulesMock,
  saveAdminSiteBonusMarginFillMock,
  getResellerSettingsMock,
  getSiteTiersMock,
  getAdminSiteTierPrincipalMock,
  getSitesMock,
  getSitesOverviewMock,
  getSiteMock,
  getSiteStatsMock,
  getAdminWithdrawRulesMock,
  getAdminSiteBonusMarginFillMock,
  getAdminSiteCommissionMarginMock,
  navigateMock,
} = vi.hoisted(() => ({
  requestVerificationMock: vi.fn(),
  createSiteMock: vi.fn(),
  setSiteStatusMock: vi.fn(),
  deleteSiteMock: vi.fn(),
  reviewSiteMock: vi.fn(),
  resumeSiteSettlementMock: vi.fn(),
  saveSiteTierMock: vi.fn(),
  setSiteTierAssignmentMock: vi.fn(),
  adjustAdminSiteTierPrincipalMock: vi.fn(),
  saveAdminSiteCommissionMarginMock: vi.fn(),
  saveResellerSettingsMock: vi.fn(),
  saveAdminWithdrawRulesMock: vi.fn(),
  saveAdminSiteBonusMarginFillMock: vi.fn(),
  getResellerSettingsMock: vi.fn(),
  getSiteTiersMock: vi.fn(),
  getAdminSiteTierPrincipalMock: vi.fn(),
  getSitesMock: vi.fn(),
  getSitesOverviewMock: vi.fn(),
  getSiteMock: vi.fn(),
  getSiteStatsMock: vi.fn(),
  getAdminWithdrawRulesMock: vi.fn(),
  getAdminSiteBonusMarginFillMock: vi.fn(),
  getAdminSiteCommissionMarginMock: vi.fn(),
  navigateMock: vi.fn(),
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

vi.mock('@tanstack/react-router', () => ({
  useLocation: () => ({ searchStr: '?tab=danger' }),
  useNavigate: () => navigateMock,
}))

vi.mock('@/components/settings/draft-navigation-provider', () => ({
  DraftNavigationProvider: (props: { children: ReactNode }) => props.children,
}))

vi.mock('@/hooks/use-draft-navigation', () => ({
  useDraftNavigation: vi.fn(),
}))

vi.mock('@/hooks/use-sidebar-badges', () => ({
  invalidateSidebarBadges: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    resumeSiteSettlement: resumeSiteSettlementMock,
    createSite: (...args: unknown[]) => createSiteMock(...args),
    setSiteStatus: (...args: unknown[]) => setSiteStatusMock(...args),
    deleteSite: (...args: unknown[]) => deleteSiteMock(...args),
    reviewSite: (...args: unknown[]) => reviewSiteMock(...args),
    saveSiteTier: (...args: unknown[]) => saveSiteTierMock(...args),
    setSiteTierAssignment: (...args: unknown[]) =>
      setSiteTierAssignmentMock(...args),
    adjustAdminSiteTierPrincipal: (...args: unknown[]) =>
      adjustAdminSiteTierPrincipalMock(...args),
    saveAdminSiteCommissionMargin: (...args: unknown[]) =>
      saveAdminSiteCommissionMarginMock(...args),
    saveResellerSettings: (...args: unknown[]) =>
      saveResellerSettingsMock(...args),
    saveAdminWithdrawRules: (...args: unknown[]) =>
      saveAdminWithdrawRulesMock(...args),
    saveAdminSiteBonusMarginFill: (...args: unknown[]) =>
      saveAdminSiteBonusMarginFillMock(...args),
    getResellerSettings: (...args: unknown[]) =>
      getResellerSettingsMock(...args),
    getSiteTiers: (...args: unknown[]) => getSiteTiersMock(...args),
    getAdminSiteTierPrincipal: (...args: unknown[]) =>
      getAdminSiteTierPrincipalMock(...args),
    getSites: (...args: unknown[]) => getSitesMock(...args),
    getSitesOverview: (...args: unknown[]) => getSitesOverviewMock(...args),
    getSite: (...args: unknown[]) => getSiteMock(...args),
    getSiteStats: (...args: unknown[]) => getSiteStatsMock(...args),
    getAdminWithdrawRules: (...args: unknown[]) =>
      getAdminWithdrawRulesMock(...args),
    getAdminSiteBonusMarginFill: (...args: unknown[]) =>
      getAdminSiteBonusMarginFillMock(...args),
    getAdminSiteCommissionMargin: (...args: unknown[]) =>
      getAdminSiteCommissionMarginMock(...args),
  }
})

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

const baseSite = {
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
} as AdminSite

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

describe('Root reseller control-plane step-up verifications', () => {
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
    getSiteTiersMock.mockResolvedValue([])
    getAdminSiteTierPrincipalMock.mockResolvedValue({
      online_principal_usd: '100',
      adjustment_usd: '0',
      effective_principal_usd: '100',
      total: 0,
      items: [],
    })
    getSitesMock.mockResolvedValue({ items: [baseSite], total: 1 })
    getSitesOverviewMock.mockResolvedValue({ sites: { active: 1 } })
    getSiteMock.mockResolvedValue({
      site: baseSite,
      audits: [],
      domains: [],
      sender_domains: [],
    })
    getSiteStatsMock.mockResolvedValue({})
    getAdminWithdrawRulesMock.mockResolvedValue({
      revision: 5,
      min_usd: '10',
      networks: ['TRC20'],
      usdt_network_fees: { TRC20: '1' },
    })
    getAdminSiteBonusMarginFillMock.mockResolvedValue({
      site_id: 42,
      enabled: false,
    })
    getAdminSiteCommissionMarginMock.mockResolvedValue({ allowed: false })
  })

  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
    useAuthStore.getState().auth.reset()
  })

  function mockFlaggedCustomerRequests() {
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/adty/admin/sites/flagged-customers') {
        return {
          data: {
            success: true,
            data: {
              total: 1,
              items: [
                {
                  user_id: 73,
                  username: 'flagged_customer',
                  site_id: 42,
                  risk_flag: 'self_use',
                  risk_reason: '',
                  reviewed: false,
                  skipped_usd: '12.50',
                },
              ],
            },
          },
        }
      }
      if (url === '/api/adty/admin/sites/reports') {
        return { data: { success: true, data: { total: 0, items: [] } } }
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    return vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { user_id: 73, reviewed: true } },
    })
  }

  it('warns that reviewing a flagged customer releases previously withheld earnings as well as future earnings', async () => {
    mockFlaggedCustomerRequests()
    renderWithQuery(<ReviewsPanel />)

    fireEvent.click(
      await screen.findByRole('button', { name: 'Review this customer' })
    )

    const dialog = await screen.findByRole('alertdialog', {
      name: 'Review this customer',
    })
    expect(dialog.textContent).toMatch(/73 \/ flagged_customer/)
    expect(dialog.textContent).toMatch(/release previously withheld earnings/i)
    expect(dialog.textContent).toMatch(/future earnings/i)
  })

  it('cancels flagged customer review without a write and confirms with convert_skipped still enabled', async () => {
    const post = mockFlaggedCustomerRequests()
    renderWithQuery(<ReviewsPanel />)
    const review = await screen.findByRole('button', {
      name: 'Review this customer',
    })

    fireEvent.click(review)
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Review this customer',
    })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(post).not.toHaveBeenCalled()

    fireEvent.click(review)
    const reopened = await screen.findByRole('alertdialog', {
      name: 'Review this customer',
    })
    fireEvent.click(within(reopened).getByRole('button', { name: 'Confirm' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledExactlyOnceWith(
        '/api/adty/admin/sites/customers/73/review',
        { convert_skipped: true }
      )
    )
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  })

  it('shows site usage breakdown and unmatched totals in USD instead of quota units', () => {
    const data = {
      stats: {
        from: '2026-12-01',
        to: '2026-12-01',
        total: {
          day: '2026-12-01',
          revenue_usd: '1.00',
          platform_usd: '0.50',
          earning_usd: '0.50',
          topup_usd: '0',
        },
        series: [],
      },
      breakdown: {
        by_model: [
          { key: 'gpt-test', quota: 500000, requests: 2, usd: '1.00' },
        ],
        by_group: [],
        by_payer: [],
        unverified: { requests: 0, quota: 0 },
        unknown_site: { requests: 1, quota: 1 },
      },
      monthly: [],
    } satisfies SiteStatsResponse

    renderWithQuery(
      <SiteBusinessStatsCard
        data={data}
        isPending={false}
        isError={false}
        onRetry={vi.fn()}
      />
    )

    const modelTable = screen.getByRole('table', { name: 'Model' })
    expect(
      within(modelTable).getByRole('columnheader', { name: 'Usage (USD)' })
    ).toBeTruthy()
    const modelRow = within(modelTable).getByRole('row', {
      name: /gpt-test/,
    })
    expect(within(modelRow).getByText('$1')).toBeTruthy()
    expect(within(modelRow).queryByText('500000')).toBeNull()
    expect(
      screen.getByText(
        'Unknown site across all consumption logs · Requests 1 · Usage (USD) $0.000002'
      )
    ).toBeTruthy()
    expect(screen.queryByText(/Usage (USD) 1000000/)).toBeNull()
  })

  it('requires adty.admin.site_create with bound fields (excluding password) in OpenSiteDialog and preserves form on cancel', async () => {
    renderWithQuery(
      <OpenSiteDialog open settings={baseSettings} onOpenChange={vi.fn()} />
    )

    const usernameInput = screen.getByLabelText(/Owner username/)
    const passwordInput = screen.getByLabelText(/Owner password/)
    const emailInput = screen.getByLabelText('Owner email (optional)')
    const displayNameInput = screen.getByLabelText('Display name (optional)')
    const costFactorInput = screen.getByLabelText(
      'Initial cost factor (optional)'
    )
    const contactInput = screen.getByLabelText('Owner contact (optional)')
    const username = '𠮷'.repeat(20)
    expect(usernameInput.hasAttribute('maxlength')).toBe(false)
    fireEvent.change(usernameInput, { target: { value: username } })
    fireEvent.change(passwordInput, { target: { value: 'SecretPass123!' } })
    fireEvent.change(emailInput, { target: { value: 'owner@partner.test' } })
    fireEvent.change(displayNameInput, { target: { value: 'Partner Owner' } })
    fireEvent.change(costFactorInput, { target: { value: '0.85' } })
    fireEvent.change(contactInput, { target: { value: '@partner_tg' } })

    const confirmCheckbox = await screen.findByRole('checkbox', {
      name: `Confirm creating standalone site owner ${username}`,
    })
    fireEvent.click(confirmCheckbox)

    requestVerificationMock.mockResolvedValueOnce(null)
    const submitBtn = screen.getByRole('button', {
      name: 'Confirm and open site',
    })
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site_create',
          context: {
            owner_username: username,
            owner_email: 'owner@partner.test',
            owner_display_name: 'Partner Owner',
            root_domain: 'example.com',
            cost_factor: '0.85',
            contact_info: '@partner_tg',
            idempotency_key: expect.stringMatching(/^open-/),
          },
        })
      )
    })
    const firstVerifyCall = requestVerificationMock.mock.calls.at(0)?.at(0) as
      | { context?: Record<string, unknown> }
      | undefined
    expect(firstVerifyCall?.context).not.toHaveProperty('owner_password')
    const expectedIdempotencyKey = String(
      firstVerifyCall?.context?.idempotency_key ?? ''
    )
    expect(createSiteMock).not.toHaveBeenCalled()
    expect((usernameInput as HTMLInputElement).value).toBe(username)

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-site-create',
    })
    createSiteMock.mockResolvedValueOnce(baseSite)
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(createSiteMock).toHaveBeenCalledWith(
        expect.objectContaining({
          owner_username: username,
          owner_email: 'owner@partner.test',
          owner_display_name: 'Partner Owner',
          root_domain: 'example.com',
          cost_factor: '0.85',
          contact_info: '@partner_tg',
        }),
        expectedIdempotencyKey,
        'proof-site-create'
      )
    })
  })

  it('does not advertise a revoked domain as active or offer certificate repair or another disable', () => {
    const cleanup = {
      id: 9,
      hostname: 'old.shop.example',
      role: 'site',
      status: 'active',
      desired_state: 'removed',
      automation_state: 'retry',
      ssl_status: 'active',
      edge_cert_status: 'ready',
      edge_cert_error: 'obsolete CNAME',
    }
    const apiDomain = {
      ...cleanup,
      id: 10,
      hostname: 'old.api.example',
      role: 'base_url',
      automation_state: 'queued',
    }
    renderWithQuery(
      <SiteDomainsCard
        site={{ ...baseSite, api_host: apiDomain.hostname }}
        domains={[
          cleanup,
          apiDomain,
          {
            ...cleanup,
            id: 11,
            hostname: 'done.shop.example',
            status: 'removed',
          },
        ]}
        senders={[]}
      />
    )
    expect(screen.getByText(cleanup.hostname)).toBeTruthy()
    expect(screen.getByText('Disabled · Retrying cleanup')).toBeTruthy()
    expect(screen.getByText('Disabled · Cleanup in progress')).toBeTruthy()
    expect(screen.queryByText('done.shop.example')).toBeNull()
    expect(screen.queryByText(`https://${apiDomain.hostname}`)).toBeNull()
    expect(screen.queryByText('Active')).toBeNull()
    expect(screen.queryByText('Certificate ready')).toBeNull()
    expect(screen.queryByText('obsolete CNAME')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Retry edge cert' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Disable' })).toBeNull()
  })

  it('shows cleanup immediately after a confirmed disable even when the detail refresh fails', async () => {
    getSiteMock
      .mockResolvedValueOnce({
        site: baseSite,
        domains: [
          {
            id: 12,
            hostname: 'retiring.example',
            role: 'site',
            status: 'active',
          },
        ],
      })
      .mockRejectedValueOnce(new Error('Refresh failed'))
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'disable-proof',
    })
    const remove = vi
      .spyOn(api, 'delete')
      .mockResolvedValue({ data: { success: true } })
    renderWithQuery(<SiteDetailPage siteId={42} />)
    fireEvent.click(
      await screen.findByRole('tab', { name: 'Domains & Access' })
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Disable' }))
    await screen.findByText('Disabled · Cleanup in progress')
    expect(remove).toHaveBeenCalledWith(
      '/api/adty/admin/sites/domains/12',
      expect.anything()
    )
    expect(screen.queryByRole('button', { name: 'Disable' })).toBeNull()
    expect(screen.getByText('retiring.example')).toBeTruthy()
  })

  it('keeps the closure actions for retained website and API domains, but never redirects a revoked hostname', () => {
    renderWithQuery(
      <CloseSiteDialog
        open
        site={baseSite}
        onOpenChange={vi.fn()}
        domains={[
          {
            id: 1,
            hostname: 'kept.example',
            role: 'site',
            status: 'active',
            close_action: 'redirect_only',
          },
          {
            id: 2,
            hostname: 'api.example',
            role: 'base_url',
            status: 'active',
            close_action: 'removed',
          },
          {
            id: 3,
            hostname: 'retired.example',
            role: 'site',
            status: 'active',
            desired_state: 'removed',
            close_action: 'removed',
          },
          { id: 4, hostname: 'gone.example', role: 'site', status: 'removed' },
        ]}
      />
    )
    expect(
      screen.getByText('kept.example · Redirect to main site')
    ).toBeTruthy()
    expect(screen.getByText('api.example · API access ends')).toBeTruthy()
    expect(
      screen.getByText('retired.example · Disabled · Cleanup in progress')
    ).toBeTruthy()
    expect(screen.queryByText(/gone\.example/)).toBeNull()
  })

  it('requires adty.admin.site.lifecycle close in CloseSiteDialog and preserves reason on cancel', async () => {
    const onOpenChange = vi.fn()
    renderWithQuery(
      <CloseSiteDialog
        open
        site={baseSite}
        domains={[]}
        onOpenChange={onOpenChange}
      />
    )

    const reasonInput = screen.getByLabelText('Reason')
    fireEvent.change(reasonInput, { target: { value: 'Contract ended' } })

    requestVerificationMock.mockResolvedValueOnce(null)
    const closeBtn = screen.getByRole('button', { name: 'Close site' })
    fireEvent.click(closeBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site.lifecycle',
          context: { site_id: 42, action: 'close' },
        })
      )
    })
    expect(setSiteStatusMock).not.toHaveBeenCalled()
    expect(onOpenChange).not.toHaveBeenCalled()
    expect((reasonInput as HTMLTextAreaElement).value).toBe('Contract ended')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-site-close',
    })
    setSiteStatusMock.mockResolvedValueOnce({ ...baseSite, status: 'closing' })
    fireEvent.click(closeBtn)

    await waitFor(() => {
      expect(setSiteStatusMock).toHaveBeenCalledWith(
        42,
        expect.objectContaining({ status: 'closed', reason: 'Contract ended' }),
        'proof-site-close'
      )
    })
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('reloads a blocked immediate closure and lets Root disable chat on the closing site', async () => {
    const site = {
      ...baseSite,
      brand: JSON.stringify({
        chat_provider: 'tawk',
        tawk_property_id: 'p',
        tawk_widget_id: 'w',
      }),
    }
    const closing = { ...site, status: 'closing', close_execute_at: 1700000000 }
    const off = { ...closing, brand: '{"chat_provider":"off"}' }
    getSiteMock
      .mockResolvedValueOnce({ site })
      .mockResolvedValueOnce({ site: closing })
      .mockResolvedValue({ site: off })
    setSiteStatusMock.mockRejectedValueOnce(new Error('Unresolved payments'))
    requestVerificationMock
      .mockResolvedValueOnce({ proof_token: 'close-proof' })
      .mockResolvedValueOnce({ proof_token: 'disable-proof' })
    const save = vi.spyOn(api, 'put').mockResolvedValue({
      data: {
        success: true,
        data: off,
      },
    })
    renderWithQuery(<SiteDetailPage siteId={42} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Close site' }))
    const dialog = within(await screen.findByRole('dialog'))
    fireEvent.click(
      dialog.getByRole('checkbox', {
        name: 'Close now without the notice period',
      })
    )
    fireEvent.change(dialog.getByLabelText('Reason'), {
      target: { value: 'incident' },
    })
    fireEvent.click(dialog.getByRole('button', { name: 'Close site' }))
    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith('Unresolved payments')
    )
    await screen.findByText('Closing')
    expect(toast.success).not.toHaveBeenCalled()
    fireEvent.click(await screen.findByRole('tab', { name: 'Basic & Brand' }))
    expect(
      screen.getByLabelText<HTMLInputElement>('Support contact').disabled
    ).toBe(true)
    fireEvent.click(
      screen.getByRole('button', { name: 'Emergency disable live chat' })
    )
    fireEvent.change(screen.getByLabelText('Reason (required)'), {
      target: { value: 'chat incident' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    await waitFor(() =>
      expect(save).toHaveBeenCalledExactlyOnceWith(
        '/api/adty/admin/sites/42',
        {
          reason: 'chat incident',
          brand: { chat_provider: 'off' },
          expected_brand: {
            chat_provider: 'tawk',
            tawk_property_id: 'p',
            tawk_widget_id: 'w',
            salesmartly_project: '',
          },
        },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'disable-proof' },
        })
      )
    )
    await screen.findByRole('radio', { name: 'Off', checked: true })
    expect(setSiteStatusMock).toHaveBeenCalledOnce()
  })

  it('allows an emergency close during the notice period after verification', async () => {
    const closing = {
      ...baseSite,
      status: 'closing' as const,
      close_execute_at: Math.floor(Date.now() / 1000) + 10 * 86_400,
    }
    renderWithQuery(
      <CloseSiteDialog
        open
        site={closing}
        domains={[]}
        onOpenChange={vi.fn()}
      />
    )
    fireEvent.click(
      screen.getByRole('checkbox', {
        name: 'Close now without the notice period',
      })
    )
    const close = screen.getByRole<HTMLButtonElement>('button', {
      name: 'Close site',
    })
    expect(close.disabled).toBe(true)
    fireEvent.change(screen.getByLabelText('Reason'), {
      target: { value: 'Urgent policy violation' },
    })
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-close-now',
    })
    setSiteStatusMock.mockResolvedValueOnce({ ...closing, status: 'closed' })
    fireEvent.click(close)

    await waitFor(() =>
      expect(setSiteStatusMock).toHaveBeenCalledWith(
        42,
        {
          status: 'closed',
          transfer_to: 0,
          claw_back: false,
          immediate: true,
          reason: 'Urgent policy violation',
        },
        'proof-close-now'
      )
    )
    expect(requestVerificationMock).toHaveBeenCalledWith(
      expect.objectContaining({
        scope: 'adty.admin.site.lifecycle',
        context: { site_id: 42, action: 'close' },
      })
    )
  })

  it('requires seven days before verifying a normal closure reschedule', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-08T04:00:00Z'))
    try {
      const closeExecuteAt = Math.floor(
        Date.parse('2026-12-20T04:00:00Z') / 1000
      )
      renderWithQuery(
        <CloseSiteDialog
          open
          site={{
            ...baseSite,
            status: 'closing',
            close_execute_at: closeExecuteAt,
          }}
          domains={[]}
          onOpenChange={vi.fn()}
        />
      )
      fireEvent.change(screen.getByLabelText('Reason'), {
        target: { value: 'Reschedule maintenance' },
      })
      const deadline = screen.getByLabelText('Closes on')
      const save = screen.getByRole<HTMLButtonElement>('button', {
        name: 'Reschedule closure',
      })
      fireEvent.change(deadline, { target: { value: '2026-12-15T11:59' } })
      expect(save.disabled).toBe(true)
      expect(requestVerificationMock).not.toHaveBeenCalled()

      fireEvent.change(deadline, { target: { value: '2026-12-15T12:00' } })
      expect(save.disabled).toBe(false)
      requestVerificationMock.mockResolvedValueOnce({
        proof_token: 'proof-reschedule',
      })
      setSiteStatusMock.mockResolvedValueOnce({
        ...baseSite,
        status: 'closing',
      })
      fireEvent.click(save)
      await waitFor(() =>
        expect(setSiteStatusMock).toHaveBeenCalledWith(
          42,
          expect.objectContaining({
            immediate: false,
            execute_at: Math.floor(Date.parse('2026-12-15T04:00:00Z') / 1000),
            expected_execute_at: closeExecuteAt,
          }),
          'proof-reschedule'
        )
      )
    } finally {
      vi.useRealTimers()
    }
  })

  it('requires adty.admin.site.lifecycle delete in SitesPanel and preserves reason on cancel', async () => {
    renderWithQuery(<SitesPanel onOpenSite={vi.fn()} />)

    const deleteTrigger = await screen.findByRole('button', { name: 'Delete' })
    fireEvent.click(deleteTrigger)

    const reasonInput = await screen.findByLabelText('Reason (optional)')
    fireEvent.change(reasonInput, { target: { value: 'Unused test site' } })

    requestVerificationMock.mockResolvedValueOnce(null)
    const confirmBtn = screen.getByRole('button', { name: 'Delete site' })
    fireEvent.click(confirmBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site.lifecycle',
          context: { site_id: 42, action: 'delete' },
        })
      )
    })
    expect(deleteSiteMock).not.toHaveBeenCalled()
    expect((reasonInput as HTMLTextAreaElement).value).toBe('Unused test site')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-sites-delete',
    })
    deleteSiteMock.mockResolvedValueOnce({
      deleted: true,
      mode: 'hard_deleted',
    })
    fireEvent.click(confirmBtn)

    await waitFor(() => {
      expect(deleteSiteMock).toHaveBeenCalledWith(
        42,
        'Unused test site',
        'proof-sites-delete'
      )
    })
  })

  it('retains unsaved support and live chat settings across site detail tabs', async () => {
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        user: {
          id: 2,
          username: 'operator',
          role: ROLE.ADMIN,
          permissions: { admin_permissions: { adty_site: { adjust: true } } },
        } as never,
      },
    }))
    getSiteStatsMock.mockResolvedValueOnce({ stats: { total: {} } })
    renderWithQuery(<SiteDetailPage siteId={42} />)
    const contact = await screen.findByLabelText('Support contact')
    fireEvent.change(contact, { target: { value: 'draft@example.com' } })
    fireEvent.click(screen.getByRole('radio', { name: 'SaleSmartly' }))
    fireEvent.change(screen.getByLabelText('SaleSmartly project ID'), {
      target: { value: 'project_1_2_3' },
    })
    fireEvent.click(screen.getByRole('tab', { name: 'Business data' }))
    expect(
      screen.queryByRole('textbox', { name: 'Support contact' })
    ).toBeNull()
    fireEvent.click(screen.getByRole('tab', { name: 'Basic & Brand' }))
    expect(
      screen.getByRole<HTMLInputElement>('textbox', { name: 'Support contact' })
        .value
    ).toBe('draft@example.com')
    expect(
      screen.getByLabelText<HTMLInputElement>('SaleSmartly project ID').value
    ).toBe('project_1_2_3')
    expect(getSiteMock).toHaveBeenCalledWith(42, expect.any(AbortSignal))
  })

  it('requires adty.admin.site.lifecycle delete in SiteDetailPage danger zone', async () => {
    renderWithQuery(<SiteDetailPage siteId={42} />)

    const reasonInput = await screen.findByLabelText('Reason (optional)')
    fireEvent.change(reasonInput, { target: { value: 'Cleanup' } })

    const triggerBtn = screen.getByRole('button', { name: 'Delete site' })
    fireEvent.click(triggerBtn)

    const confirmButtons = await screen.findAllByRole('button', {
      name: 'Delete site',
    })
    const confirmBtn = confirmButtons.at(-1)
    expect(confirmBtn).toBeDefined()

    requestVerificationMock.mockResolvedValueOnce(null)
    if (confirmBtn) fireEvent.click(confirmBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site.lifecycle',
          context: { site_id: 42, action: 'delete' },
        })
      )
    })
    expect(deleteSiteMock).not.toHaveBeenCalled()
    expect((reasonInput as HTMLTextAreaElement).value).toBe('Cleanup')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-detail-delete',
    })
    deleteSiteMock.mockResolvedValueOnce({
      deleted: true,
      mode: 'hard_deleted',
    })
    if (confirmBtn) fireEvent.click(confirmBtn)

    await waitFor(() => {
      expect(deleteSiteMock).toHaveBeenCalledWith(
        42,
        'Cleanup',
        'proof-detail-delete'
      )
    })
  })

  it.each([
    {
      section: 'domains' as const,
      key: 'max_custom_domains_per_site' as const,
      label: 'Custom domains per site',
      initial: 2,
    },
    {
      section: 'supply' as const,
      key: 'markup_increase_delay_hours' as const,
      label: 'Supply price increase delay (hours, 0 = immediate)',
      initial: 24,
    },
  ])(
    'requires an explicit zero to save $key as zero',
    async ({ section, key, label, initial }) => {
      getResellerSettingsMock.mockResolvedValue({
        ...baseSettings,
        [key]: initial,
      })
      renderWithQuery(
        <SettingsPanel section={section} canWrite canWriteSecrets />
      )

      fireEvent.click(await screen.findByText('Advanced settings'))
      const input = screen.getByLabelText(label) as HTMLInputElement
      const save = screen.getByRole('button', {
        name: 'Save',
      }) as HTMLButtonElement
      expect(input.value).toBe(String(initial))
      fireEvent.change(input, { target: { value: '' } })
      expect(save.disabled).toBe(true)
      fireEvent.click(save)
      expect(requestVerificationMock).not.toHaveBeenCalled()
      expect(saveResellerSettingsMock).not.toHaveBeenCalled()

      fireEvent.change(input, { target: { value: '0' } })
      expect(save.disabled).toBe(false)
      requestVerificationMock.mockResolvedValueOnce({
        proof_token: 'proof-rule-zero',
      })
      saveResellerSettingsMock.mockResolvedValueOnce({
        ...baseSettings,
        [key]: 0,
      })
      fireEvent.click(save)
      await waitFor(() => {
        expect(saveResellerSettingsMock).toHaveBeenCalledWith(
          expect.objectContaining({ [key]: 0 }),
          'proof-rule-zero'
        )
      })
    }
  )

  it('requires adty.admin.reseller.settings update in SettingsPanel and preserves draft on cancel', async () => {
    renderWithQuery(<SettingsPanel section='supply' canWrite canWriteSecrets />)

    const telegramInput = await screen.findByLabelText(
      'Official partner Telegram'
    )
    fireEvent.change(telegramInput, { target: { value: '@partner_support' } })

    requestVerificationMock.mockResolvedValueOnce(null)
    const saveBtn = screen.getByRole('button', { name: 'Save' })
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.reseller.settings',
          context: { action: 'update' },
        })
      )
    })
    expect(saveResellerSettingsMock).not.toHaveBeenCalled()
    expect((telegramInput as HTMLInputElement).value).toBe('@partner_support')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-reseller-settings',
    })
    saveResellerSettingsMock.mockResolvedValueOnce({
      ...baseSettings,
      partner_contact_telegram: '@partner_support',
    })
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(saveResellerSettingsMock).toHaveBeenCalledWith(
        expect.objectContaining({
          partner_contact_telegram: '@partner_support',
        }),
        'proof-reseller-settings'
      )
    })
  })

  it('requires adty.admin.withdraw.settings update in WithdrawRulesPanel and preserves inputs on cancel', async () => {
    renderWithQuery(<WithdrawRulesPanel />)

    const minInput = await screen.findByLabelText('Minimum withdrawal (USD)')
    await waitFor(() => {
      expect((minInput as HTMLInputElement).value).toBe('10')
    })
    fireEvent.change(minInput, { target: { value: '25' } })

    requestVerificationMock.mockResolvedValueOnce(null)
    const saveBtn = screen.getByRole('button', { name: 'Save' })
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.withdraw.settings',
          context: { action: 'update' },
        })
      )
    })
    expect(saveAdminWithdrawRulesMock).not.toHaveBeenCalled()
    expect((minInput as HTMLInputElement).value).toBe('25')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-withdraw-rules',
    })
    saveAdminWithdrawRulesMock.mockResolvedValueOnce(undefined)
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(saveAdminWithdrawRulesMock).toHaveBeenCalledWith(
        {
          expected_revision: 5,
          min_usd: '25',
          networks: ['TRC20'],
          usdt_network_fees: { TRC20: '1' },
        },
        'proof-withdraw-rules'
      )
    })
  })

  it('requires adty.admin.bonus_method.write margin_fill in SiteMarginPoliciesCard and aborts on cancel', async () => {
    renderWithQuery(<SiteMarginPoliciesCard siteId={42} siteStatus='active' />)

    const toggle = await screen.findByRole('switch', {
      name: /Allow this site to use margin to cover top-up bonuses/,
    })

    requestVerificationMock.mockResolvedValueOnce(null)
    fireEvent.click(toggle)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.bonus_method.write',
          context: { site_id: 42, action: 'margin_fill' },
        })
      )
    })
    expect(saveAdminSiteBonusMarginFillMock).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-margin-fill',
    })
    saveAdminSiteBonusMarginFillMock.mockResolvedValueOnce(undefined)
    fireEvent.click(toggle)

    await waitFor(() => {
      expect(saveAdminSiteBonusMarginFillMock).toHaveBeenCalledWith(
        42,
        true,
        'proof-margin-fill'
      )
    })
  })

  it('requires adty.admin.site.lifecycle commission_margin in SiteMarginPoliciesCard and aborts on cancel', async () => {
    renderWithQuery(<SiteMarginPoliciesCard siteId={42} siteStatus='active' />)

    const toggle = await screen.findByRole('switch', {
      name: /Cover commission from margin/,
    })

    requestVerificationMock.mockResolvedValueOnce(null)
    fireEvent.click(toggle)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site.lifecycle',
          context: { site_id: 42, action: 'commission_margin' },
        })
      )
    })
    expect(saveAdminSiteCommissionMarginMock).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-commission-margin',
    })
    saveAdminSiteCommissionMarginMock.mockResolvedValueOnce(undefined)
    fireEvent.click(toggle)

    await waitFor(() => {
      expect(saveAdminSiteCommissionMarginMock).toHaveBeenCalledWith(
        42,
        true,
        'proof-commission-margin'
      )
    })
  })

  it('requires adty.admin.site.lifecycle tiers_update in SiteTiersPanel and preserves draft on cancel', async () => {
    renderWithQuery(<SiteTiersPanel />)

    fireEvent.click(await screen.findByRole('button', { name: 'Add level' }))

    const codeInput = screen.getByLabelText('Level code')
    const nameInput = screen.getByLabelText('Level name')
    const costInput = screen.getByLabelText(
      'Supply discount (required, greater than 0)'
    )
    fireEvent.change(codeInput, { target: { value: 'gold' } })
    fireEvent.change(nameInput, { target: { value: 'Gold' } })
    fireEvent.change(costInput, { target: { value: '0.8' } })

    requestVerificationMock.mockResolvedValueOnce(null)
    const saveBtn = screen.getByRole('button', { name: 'Save' })
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site.lifecycle',
          context: { site_id: 0, action: 'tiers_update' },
        })
      )
    })
    expect(saveSiteTierMock).not.toHaveBeenCalled()
    expect((codeInput as HTMLInputElement).value).toBe('gold')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-tiers-update',
    })
    saveSiteTierMock.mockResolvedValueOnce([])
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(saveSiteTierMock).toHaveBeenCalledWith(
        expect.objectContaining({
          code: 'gold',
          name: 'Gold',
          cost_factor: '0.8',
        }),
        true,
        'proof-tiers-update'
      )
    })
  })

  it('requires adty.admin.site.lifecycle tier and tier_principal in SiteTierControl', async () => {
    getSiteTiersMock.mockResolvedValue([
      {
        code: 'gold',
        name: 'Gold',
        min_effective_users: 0,
        min_principal_usd: '100',
        min_consumption_usd: '0',
        cost_factor: '0.8',
        deposit_usd: '0',
        enabled: true,
        sort_order: 1,
      },
    ])

    renderWithQuery(<SiteTierControl site={baseSite} />)

    const tierSelect = await screen.findByLabelText('Level assignment')
    await waitFor(() => {
      expect(screen.getByRole('option', { name: 'Pin to Gold' })).toBeTruthy()
    })
    fireEvent.change(tierSelect, { target: { value: 'gold' } })

    requestVerificationMock.mockResolvedValueOnce(null)
    const saveBtn = screen.getByRole('button', { name: 'Save' })
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site.lifecycle',
          context: { site_id: 42, action: 'tier' },
        })
      )
    })
    expect(setSiteTierAssignmentMock).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-site-tier',
    })
    setSiteTierAssignmentMock.mockResolvedValueOnce(undefined)
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(setSiteTierAssignmentMock).toHaveBeenCalledWith(
        42,
        'gold',
        'manual',
        'proof-site-tier'
      )
    })

    const amountInput = screen.getByLabelText('Delta amount (USD)')
    const reasonInput = screen.getByLabelText('Reason')
    fireEvent.change(amountInput, { target: { value: '500' } })
    fireEvent.change(reasonInput, { target: { value: 'Offline wire' } })

    requestVerificationMock.mockResolvedValueOnce(null)
    const adjustBtn = screen.getByRole('button', {
      name: 'Adjust tier recharge',
    })
    fireEvent.click(adjustBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site.lifecycle',
          context: { site_id: 42, action: 'tier_principal' },
        })
      )
    })
    expect(adjustAdminSiteTierPrincipalMock).not.toHaveBeenCalled()
    expect((amountInput as HTMLInputElement).value).toBe('500')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-tier-principal',
    })
    adjustAdminSiteTierPrincipalMock.mockResolvedValueOnce({
      adjustment_id: 1,
      effective_principal_usd: '600',
    })
    fireEvent.click(adjustBtn)

    await waitFor(() => {
      expect(adjustAdminSiteTierPrincipalMock).toHaveBeenCalledWith(
        42,
        { mode: 'delta', amount_usd: '500', reason: 'Offline wire' },
        expect.any(String),
        'proof-tier-principal'
      )
    })
  })

  it.each([
    '',
    'usage earnings 1.20 do not match durable events 1.23 (through 2026-12-03, difference 0.03 USD)',
  ])(
    'reports the final settlement hold returned by the server (%s)',
    async (reason) => {
      renderWithQuery(
        <SiteBasicBrandForm
          site={{ ...baseSite, settle_hold_reason: 'previous mismatch' }}
        />
      )
      requestVerificationMock.mockResolvedValueOnce({
        proof_token: 'resume-proof',
      })
      resumeSiteSettlementMock.mockResolvedValueOnce({
        ...baseSite,
        settle_hold_reason: reason,
      })
      fireEvent.click(screen.getByRole('button', { name: 'Resume settlement' }))
      fireEvent.change(screen.getByLabelText('Reason'), {
        target: { value: 'verified previous mismatch' },
      })
      fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
      await waitFor(() => {
        if (reason) {
          expect(toast.error).toHaveBeenCalledWith(
            'Settlement is on hold through 2026-12-03. Daily total: 1.20 USD. Event total: 1.23 USD. Difference: 0.03 USD.'
          )
        } else {
          expect(toast.success).toHaveBeenCalledWith('Settlement resumed')
        }
      })
    }
  )

  it('shows every hold and binds release to the selected cause', async () => {
    renderWithQuery(
      <SiteBasicBrandForm
        site={{
          ...baseSite,
          settle_hold_reason: 'operating_shortfall',
          settle_holds: {
            operating_shortfall: 'operating_shortfall',
            earning_needs_review: 'legacy task earnings require finance review',
          },
        }}
      />
    )
    expect(screen.getByText('Earnings require finance review')).toBeTruthy()
    expect(
      screen.getAllByRole('button', { name: 'Resume settlement' })
    ).toHaveLength(1)
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'release-operating-proof',
    })
    resumeSiteSettlementMock.mockResolvedValueOnce({
      ...baseSite,
      settle_hold_reason: 'legacy task earnings require finance review',
      settle_holds: {
        earning_needs_review: 'legacy task earnings require finance review',
      },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Resume settlement' }))
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    await waitFor(() => {
      expect(resumeSiteSettlementMock).toHaveBeenCalledWith(
        42,
        { hold_code: 'operating_shortfall', reason: '' },
        'release-operating-proof'
      )
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          context: {
            site_id: 42,
            action: 'settlement_resume',
            hold_code: 'operating_shortfall',
            reason: '',
          },
        })
      )
    })
  })

  it('requires adty.admin.site.lifecycle review in SiteBasicBrandForm and aborts on cancel', async () => {
    renderWithQuery(
      <SiteBasicBrandForm site={{ ...baseSite, status: 'pending' }} />
    )

    requestVerificationMock.mockResolvedValueOnce(null)
    const approveBtn = screen.getByRole('button', { name: 'Approve' })
    fireEvent.click(approveBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site.lifecycle',
          context: { site_id: 42, action: 'review' },
        })
      )
    })
    expect(reviewSiteMock).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-site-review',
    })
    reviewSiteMock.mockResolvedValueOnce({ ...baseSite, status: 'active' })
    fireEvent.click(approveBtn)

    await waitFor(() => {
      expect(reviewSiteMock).toHaveBeenCalledWith(
        42,
        { approve: true, note: '' },
        'proof-site-review'
      )
    })
  })
})

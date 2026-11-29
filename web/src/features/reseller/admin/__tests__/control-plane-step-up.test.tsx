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

import { CloseSiteDialog } from '../components/close-site-dialog'
import { OpenSiteDialog } from '../components/open-site-dialog'
import { SettingsPanel } from '../components/settings-panel'
import { SiteDetailPage } from '../components/site-detail-page'
import { SiteMarginPoliciesCard } from '../components/site-detail-pricing-cards'
import { SitesPanel } from '../components/sites-panel'
import { WithdrawRulesPanel } from '../components/withdraw-rules-panel'
import type { AdminSite, ResellerSettings } from '../types'

const {
  requestVerificationMock,
  createSiteMock,
  setSiteStatusMock,
  deleteSiteMock,
  saveResellerSettingsMock,
  saveAdminWithdrawRulesMock,
  saveAdminSiteBonusMarginFillMock,
  getResellerSettingsMock,
  getSiteTiersMock,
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
  saveResellerSettingsMock: vi.fn(),
  saveAdminWithdrawRulesMock: vi.fn(),
  saveAdminSiteBonusMarginFillMock: vi.fn(),
  getResellerSettingsMock: vi.fn(),
  getSiteTiersMock: vi.fn(),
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
    createSite: (...args: unknown[]) => createSiteMock(...args),
    setSiteStatus: (...args: unknown[]) => setSiteStatusMock(...args),
    deleteSite: (...args: unknown[]) => deleteSiteMock(...args),
    saveResellerSettings: (...args: unknown[]) =>
      saveResellerSettingsMock(...args),
    saveAdminWithdrawRules: (...args: unknown[]) =>
      saveAdminWithdrawRulesMock(...args),
    saveAdminSiteBonusMarginFill: (...args: unknown[]) =>
      saveAdminSiteBonusMarginFillMock(...args),
    getResellerSettings: (...args: unknown[]) =>
      getResellerSettingsMock(...args),
    getSiteTiers: (...args: unknown[]) => getSiteTiersMock(...args),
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
      min_usd: '10',
      fee_usd: '1',
      usdt_usd_rate: '1',
    })
    getAdminSiteBonusMarginFillMock.mockResolvedValue({
      site_id: 42,
      enabled: false,
    })
    getAdminSiteCommissionMarginMock.mockResolvedValue({ allowed: false })
  })

  afterEach(() => {
    cleanup()
    useAuthStore.getState().auth.reset()
  })

  it('requires adty.admin.site.lifecycle create in OpenSiteDialog and preserves form on cancel', async () => {
    renderWithQuery(
      <OpenSiteDialog open settings={baseSettings} onOpenChange={vi.fn()} />
    )

    const usernameInput = screen.getByLabelText(/Owner username/)
    const passwordInput = screen.getByLabelText(/Owner password/)
    fireEvent.change(usernameInput, { target: { value: 'partner_new' } })
    fireEvent.change(passwordInput, { target: { value: 'SecretPass123!' } })

    const confirmCheckbox = await screen.findByRole('checkbox', {
      name: 'Confirm creating standalone site owner partner_new',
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
          scope: 'adty.admin.site.lifecycle',
          context: { site_id: 0, action: 'create' },
        })
      )
    })
    expect(createSiteMock).not.toHaveBeenCalled()
    expect((usernameInput as HTMLInputElement).value).toBe('partner_new')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-site-create',
    })
    createSiteMock.mockResolvedValueOnce(baseSite)
    fireEvent.click(submitBtn)

    await waitFor(() => {
      expect(createSiteMock).toHaveBeenCalledWith(
        expect.objectContaining({ owner_username: 'partner_new' }),
        expect.any(String),
        'proof-site-create'
      )
    })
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
          min_usd: '25',
          fee_usd: '1',
          usdt_usd_rate: '1',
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
})

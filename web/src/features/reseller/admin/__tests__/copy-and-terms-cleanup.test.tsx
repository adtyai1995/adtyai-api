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
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsPanel } from '../components/settings-panel'
import { SiteBasicBrandForm } from '../components/site-basic-brand-form'
import { SiteFundPanel } from '../components/site-fund-panel'
import type { AdminSite, ResellerSettings } from '../types'

const {
  getResellerSettingsMock,
  getResellerEdgeStatusMock,
  getAdminSiteWalletsMock,
  getAdminFundAnomaliesMock,
  getAdminSiteWalletLedgerMock,
  getAdminAnomalyDispositionsMock,
} = vi.hoisted(() => ({
  getResellerSettingsMock: vi.fn(),
  getResellerEdgeStatusMock: vi.fn(),
  getAdminSiteWalletsMock: vi.fn(),
  getAdminFundAnomaliesMock: vi.fn(),
  getAdminSiteWalletLedgerMock: vi.fn(),
  getAdminAnomalyDispositionsMock: vi.fn(),
}))

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getResellerSettings: (...args: unknown[]) =>
      getResellerSettingsMock(...args),
    getResellerEdgeStatus: (...args: unknown[]) =>
      getResellerEdgeStatusMock(...args),
    getAdminSiteWallets: (...args: unknown[]) =>
      getAdminSiteWalletsMock(...args),
    getAdminFundAnomalies: (...args: unknown[]) =>
      getAdminFundAnomaliesMock(...args),
    getAdminSiteWalletLedger: (...args: unknown[]) =>
      getAdminSiteWalletLedgerMock(...args),
    getAdminAnomalyDispositions: (...args: unknown[]) =>
      getAdminAnomalyDispositionsMock(...args),
  }
})

vi.mock('@/components/confirm-dialog', () => ({
  ConfirmDialog: () => null,
}))

vi.mock('@/hooks/use-sidebar-badges', () => ({
  invalidateSidebarBadges: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

vi.mock('@/hooks/use-draft-navigation', () => ({
  useDraftNavigation: vi.fn(),
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    i18n: { language: 'en', resolvedLanguage: 'en' },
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

const baseResellerSettings: ResellerSettings = {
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

describe('adty-site-admin copy updates and obsolete terms removal', () => {
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
    useAuthStore.getState().auth.reset()
  })

  it('omits the obsolete site_customer_terms version notice in SettingsPanel', async () => {
    getResellerSettingsMock.mockResolvedValueOnce(baseResellerSettings)

    renderWithQuery(
      <SettingsPanel section='policies' canWrite canWriteSecrets />
    )

    await waitFor(() => {
      expect(screen.getByText('Advanced settings')).toBeTruthy()
    })
    expect(screen.queryByText(/Site customer terms version/i)).toBeNull()
  })

  it('marks a cleared or short close-notice period invalid and blocks saving', async () => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'root',
      role: ROLE.SUPER_ADMIN,
      status: 1,
    } as never)
    getResellerSettingsMock.mockResolvedValueOnce(baseResellerSettings)

    renderWithQuery(
      <SettingsPanel section='policies' canWrite canWriteSecrets={false} />
    )
    await waitFor(() =>
      expect(screen.getByText('Advanced settings')).toBeTruthy()
    )
    fireEvent.click(screen.getByText('Advanced settings'))

    const days = screen.getByLabelText<HTMLInputElement>(
      'Close notice days (at least 7)'
    )
    const save = screen.getByRole<HTMLButtonElement>('button', { name: 'Save' })
    expect(days.getAttribute('min')).toBe('7')
    expect(days.getAttribute('step')).toBe('1')

    fireEvent.change(days, { target: { value: '' } })
    expect(days.getAttribute('aria-invalid')).toBe('true')
    expect(
      screen.getByText(
        'Close notice must be a whole number of at least 7 days.'
      )
    ).toBeTruthy()
    expect(save.disabled).toBe(true)

    fireEvent.change(days, { target: { value: '6' } })
    expect(days.getAttribute('aria-invalid')).toBe('true')
    expect(save.disabled).toBe(true)

    fireEvent.change(days, { target: { value: '8' } })
    expect(days.getAttribute('aria-invalid')).toBeNull()
    expect(
      screen.queryByText(
        'Close notice must be a whole number of at least 7 days.'
      )
    ).toBeNull()
    expect(save.disabled).toBe(false)
  })

  it('explains how a direct margin credit affects cycle resets and customer redemption codes', async () => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'root',
      display_name: 'Root',
      role: ROLE.SUPER_ADMIN,
      status: 1,
      email: 'root@example.com',
      quota: 0,
      used_quota: 0,
      request_count: 0,
      group: 'default',
    })
    getAdminSiteWalletsMock.mockResolvedValueOnce([])
    getAdminFundAnomaliesMock.mockResolvedValueOnce([])
    getAdminSiteWalletLedgerMock.mockResolvedValueOnce({
      total: 0,
      items: [],
      page: 1,
      page_size: 20,
    })
    getAdminAnomalyDispositionsMock.mockResolvedValueOnce({
      total: 0,
      items: [],
    })

    renderWithQuery(<SiteFundPanel siteId={5} />)

    const hint = await screen.findByText(
      /Owners can use excess margin for customer redemption codes/
    )
    expect(hint.textContent).toContain('not main-site customer wallets')
    expect(hint.textContent).toContain(
      'qualifying top-ups this cycle must reach 10% of the largest of three amounts'
    )
    expect(hint.textContent).toContain(
      'the cycle margin target, the target tier’s required deposit, or max(cycle usage, carried holds) ÷ 0.9'
    )
    expect(
      screen.queryByText(/manual customer\/team balance credits/i)
    ).toBeNull()
    expect(screen.queryByText(/recharge codes/i)).toBeNull()
  })

  it('renders resolved anomaly dispositions as terminal without review/close action buttons', async () => {
    useAuthStore.setState({
      auth: {
        ...useAuthStore.getState().auth,
        user: { id: 1, username: 'root', role: 100 } as never,
      },
    })
    getAdminSiteWalletsMock.mockResolvedValueOnce([])
    getAdminFundAnomaliesMock.mockResolvedValueOnce([])
    getAdminSiteWalletLedgerMock.mockResolvedValueOnce({
      total: 0,
      items: [],
      page: 1,
      page_size: 20,
    })
    getAdminAnomalyDispositionsMock.mockResolvedValueOnce({
      total: 1,
      items: [
        {
          id: 99,
          kind: 'balance_ledger_gap',
          ref: 'site:5:close-negative',
          status: 'resolved',
          note: 'Auto-resolved once debt cleared',
          operator_id: 0,
        },
      ],
    })

    renderWithQuery(<SiteFundPanel siteId={5} />)

    await waitFor(() => {
      expect(screen.getAllByText('Resolved').length).toBeGreaterThanOrEqual(2)
    })
    expect(screen.queryByRole('button', { name: 'Mark reviewing' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Close' })).toBeNull()
  })

  it('uses redemption codes wording for the voucher purchase link hint in SiteBasicBrandForm', () => {
    const site: AdminSite = {
      id: 5,
      owner_user_id: 10,
      owner_username: 'owner',
      subdomain: 'demo',
      root_domain: 'example.com',
      host: 'demo.example.com',
      status: 'active',
      cost_factor: null,
      tier_cost_factor: null,
      tier_month: '',
      visibility: '{}',
      brand: JSON.stringify({ name: 'Demo' }),
      contact_info: '',
      opened_by: 'apply',
      review_note: '',
      close_requested_at: 0,
      close_execute_at: 0,
      close_transfer_to: 0,
      close_claw_back: false,
      close_reason: '',
      closed_at: 0,
      customers: 0,
      created_at: 1700000000,
      updated_at: 1700000000,
    }

    renderWithQuery(<SiteBasicBrandForm site={site} />)

    expect(
      screen.getByText(
        'Optional external link shown to customers on the wallet page for purchasing redemption codes.'
      )
    ).toBeTruthy()
    expect(screen.queryByText(/purchasing recharge codes/i)).toBeNull()
  })

  it('renders mainland edge CDN controls and truthful no-data probe state in domains settings', async () => {
    getResellerSettingsMock.mockResolvedValueOnce({
      ...baseResellerSettings,
      root_domains: ['adtyai-fz.top'],
      aliyun_domain: 'adtyai-fz.top',
      domain_mainland_target: 'cn.adtyaicf.top',
      cname_target: 'edge.adtyaicf.top',
      fallback_origin: 'origin.adtyaicf.top',
      edge_mainland_enabled: true,
      edge_acme_alias_suffix: 'acme.adtyaicf.top',
      edge_node_ip: '47.242.10.20',
      cloudflare_token_configured: true,
      cloudflare_zone_id: 'zone123',
      cloudflare_configured: true,
    })
    getResellerEdgeStatusMock.mockResolvedValueOnce({
      edge_mainland_enabled: true,
      edge_acme_staging: false,
      edge_node_ip: '47.242.10.20',
      edge_failover_to_cf: false,
      edge_probe_enabled: false,
      edge_token_configured: true,
      domain_mainland_target: 'cn.adtyaicf.top',
      edge_acme_alias_suffix: 'acme.adtyaicf.top',
      wildcard_cert: {
        cert_name: '*.adtyai-fz.top',
        challenge_host: '_acme-challenge.adtyai-fz.top',
        alias_fqdn: 'wild.acme.adtyaicf.top',
        environment: 'production',
        status: 'waiting_dns',
        not_after: 0,
        last_error: '',
        last_issued_at: 0,
        attempts: 0,
      },
      custom_cert_counts: {
        total: 2,
        ready: 1,
        waiting_dns: 1,
        issuing: 0,
        failed: 0,
      },
      manifest_pull: null,
      dns_sync: null,
      probe: null,
    })

    renderWithQuery(
      <SettingsPanel section='domains' canWrite canWriteSecrets />
    )

    await waitFor(() => {
      expect(
        screen.getByRole('heading', {
          name: 'Mainland China acceleration (Edge CDN)',
        })
      ).toBeTruthy()
    })
    await waitFor(() => {
      expect(screen.getByText('*.adtyai-fz.top')).toBeTruthy()
    })
    expect(screen.getByText('wild.acme.adtyaicf.top')).toBeTruthy()
    expect(
      screen.getByText('Custom site certificates: 1 / 2 ready')
    ).toBeTruthy()
    expect(screen.getByText('Fail over to Cloudflare')).toBeTruthy()
    expect(screen.queryByText('Healthy')).toBeNull()
    expect(screen.getAllByText('No data').length).toBeGreaterThanOrEqual(2)
  })
})

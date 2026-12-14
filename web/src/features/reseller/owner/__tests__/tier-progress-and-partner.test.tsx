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
import { cleanup, render, screen, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  formatCostFactor,
  formatRatePercent,
} from '@/features/marketing/partner/partner-utils'

import {
  getOwnerPartnerEarnings,
  getOwnerPartnerOverview,
  getOwnerPartnerSites,
  getOwnerSiteTierProgress,
} from '../api'
import { SitePartnerPanel } from '../components/site-partner-panel'
import { SiteTierProgressCard } from '../components/site-tier-progress-card'
import type { OwnerPartnerOverview, OwnerSiteTierProgress } from '../types'

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getOwnerSiteTierProgress: vi.fn(),
    getOwnerPartnerOverview: vi.fn(),
    getOwnerPartnerSites: vi.fn(),
    getOwnerPartnerEarnings: vi.fn(),
  }
})

vi.mock('@tanstack/react-router', () => ({
  Link: (props: {
    children?: ReactNode
    to?: string
    params?: Record<string, string>
    className?: string
  }) => {
    const href = Object.entries(props.params ?? {}).reduce(
      (acc, [key, value]) => acc.replaceAll(`$${key}`, value),
      props.to ?? '#'
    )
    return (
      <a href={href} className={props.className}>
        {props.children}
      </a>
    )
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

function makeTierProgress(
  overrides: Partial<OwnerSiteTierProgress> = {}
): OwnerSiteTierProgress {
  return {
    tier_code: 'silver',
    tier_name: 'Silver',
    tier_mode: 'auto',
    cost_factor: '0.92',
    deposit_required_usd: '200',
    partner_referral_rate: '5',
    effective_principal_usd: '6000',
    margin_balance_usd: '200',
    next_tier: {
      code: 'gold',
      name: 'Gold',
      cost_factor: '0.88',
      min_principal_usd: '5000',
      deposit_usd: '500',
      principal_remaining_usd: '0',
      deposit_remaining_usd: '300',
    },
    tiers: [
      {
        code: 'diamond',
        name: 'Diamond',
        min_principal_usd: '0',
        deposit_usd: '0',
        cost_factor: '0.95',
        partner_referral_rate: '3',
        is_default: true,
        is_current: false,
        principal_met: true,
        deposit_met: true,
        qualified: true,
      },
      {
        code: 'silver',
        name: 'Silver',
        min_principal_usd: '2000',
        deposit_usd: '200',
        cost_factor: '0.92',
        partner_referral_rate: '5',
        is_default: false,
        is_current: true,
        principal_met: true,
        deposit_met: true,
        qualified: true,
      },
      {
        code: 'gold',
        name: 'Gold',
        min_principal_usd: '5000',
        deposit_usd: '500',
        cost_factor: '0.88',
        partner_referral_rate: '8',
        is_default: false,
        is_current: false,
        principal_met: true,
        deposit_met: false,
        qualified: false,
      },
    ],
    ...overrides,
  }
}

function makePartnerOverview(
  overrides: Partial<OwnerPartnerOverview> = {}
): OwnerPartnerOverview {
  return {
    partner_code: 'PARTNER88',
    share_url: 'https://main.example.com/partner?ref=PARTNER88',
    share_url_configured: true,
    site_status: 'active',
    link_active: true,
    default_rate_percent: 10,
    freeze_days: 7,
    referred_count: 3,
    pending_lead_count: 2,
    total_earned_usd: '420.00',
    frozen_usd: '85.25',
    pending_hour_usd: '12.50',
    ...overrides,
  }
}

describe('SiteTierProgressCard', () => {
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('shows dual-condition progress, tier statuses, remaining margin, and top-up link when principal is met but margin is short', async () => {
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(makeTierProgress())

    renderWithQuery(<SiteTierProgressCard />)

    expect(await screen.findByText('Next level: Gold')).toBeTruthy()
    expect(screen.getByText('Automatic upgrade')).toBeTruthy()
    expect(screen.getByText('Met')).toBeTruthy()
    expect(screen.getByText('$6,000.00 / $5,000.00')).toBeTruthy()
    expect(screen.getByText('$300.00 remaining')).toBeTruthy()
    expect(screen.getByText('$200.00 / $500.00')).toBeTruthy()

    const topUpLink = screen.getByRole('link', { name: 'Top up margin' })
    expect(topUpLink.getAttribute('href')).toBe('/site-owner/wallets')

    const tierTable = screen.getByRole('table', {
      name: 'All enabled site levels',
    })
    const rows = within(tierTable).getAllByRole('row')
    expect(within(rows[1]).getByText('Qualified')).toBeTruthy()
    expect(within(rows[2]).getByText('Current level')).toBeTruthy()
    expect(within(rows[3]).getByText('Not yet met')).toBeTruthy()
  })

  it('distinguishes the current level rate from the effective rate for the existing referral', async () => {
    const progress = {
      ...makeTierProgress(),
      effective_referrer_rate: '12',
      effective_referrer_rate_source: 'tier' as const,
    }
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(progress)

    renderWithQuery(<SiteTierProgressCard />)

    const effectiveRate = await screen.findByText('Existing referral rate')
    expect(effectiveRate.nextElementSibling?.textContent).toContain('12%')
    expect(effectiveRate.nextElementSibling?.textContent).toContain(
      'Site level'
    )
    const policyRate = screen.getByText('Current level referral rate')
    expect(policyRate.nextElementSibling?.textContent).toBe('5%')
  })

  it('shows highest site level notice when next_tier is null', async () => {
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(
      makeTierProgress({
        tier_code: 'gold',
        tier_name: 'Gold',
        cost_factor: '0.88',
        deposit_required_usd: '500',
        partner_referral_rate: '8',
        effective_principal_usd: '8000',
        margin_balance_usd: '600',
        next_tier: null,
        tiers: [
          {
            code: 'gold',
            name: 'Gold',
            min_principal_usd: '5000',
            deposit_usd: '500',
            cost_factor: '0.88',
            partner_referral_rate: '8',
            is_default: false,
            is_current: true,
            principal_met: true,
            deposit_met: true,
            qualified: true,
          },
        ],
      })
    )

    renderWithQuery(<SiteTierProgressCard />)

    expect(
      await screen.findByText('You have reached the highest site level')
    ).toBeTruthy()
    expect(screen.queryByRole('link', { name: 'Top up margin' })).toBeNull()
  })

  it('shows pinned by platform badge and description without highest-tier banner when tier_mode is manual', async () => {
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(
      makeTierProgress({ tier_mode: 'manual', next_tier: null })
    )

    renderWithQuery(<SiteTierProgressCard />)

    expect(await screen.findByText('Pinned by platform')).toBeTruthy()
    expect(
      screen.getByText(
        'Your site level is currently pinned by the platform. Dual-condition progress is shown for reference.'
      )
    ).toBeTruthy()
    expect(screen.queryByText('Automatic upgrade')).toBeNull()
    expect(
      screen.queryByText('You have reached the highest site level')
    ).toBeNull()
  })

  it('explains that automatic level changes continue during the notice period', async () => {
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(makeTierProgress())

    renderWithQuery(<SiteTierProgressCard closing />)

    expect(
      await screen.findByText(
        'Automatic site level upgrades and downgrades continue during the notice period. You can still add margin.'
      )
    ).toBeTruthy()
    expect(screen.getByText('Next level: Gold')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Top up margin' })).toBeTruthy()
  })

  it('explains the pinned level behavior during the notice period', async () => {
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(
      makeTierProgress({ tier_mode: 'manual' })
    )

    renderWithQuery(<SiteTierProgressCard closing />)

    expect(
      await screen.findByText(
        'Your site level remains pinned during the notice period. You can still add margin.'
      )
    ).toBeTruthy()
  })

  it('does not falsely claim highest level when tiers list is empty and next_tier is null', async () => {
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(
      makeTierProgress({
        tier_code: '',
        tier_name: '',
        next_tier: null,
        tiers: [],
      })
    )

    renderWithQuery(<SiteTierProgressCard />)

    expect(await screen.findByText('No site levels')).toBeTruthy()
    expect(
      screen.queryByText('You have reached the highest site level')
    ).toBeNull()
  })

  it('preserves up to 6 fractional digits without trailing zeros in tier progress and partner utils', async () => {
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(
      makeTierProgress({
        cost_factor: '0.875432',
        partner_referral_rate: '2.123450',
      })
    )

    renderWithQuery(<SiteTierProgressCard />)

    expect(await screen.findByText('0.875432')).toBeTruthy()
    expect(screen.getByText('2.12345%')).toBeTruthy()
    expect(formatCostFactor('0.875432')).toBe('0.875432')
    expect(formatCostFactor('0.850000')).toBe('0.85')
    expect(formatRatePercent('2.123456')).toBe('2.123456')
    expect(formatRatePercent('5.000000')).toBe('5')
  })
})

describe('SitePartnerPanel', () => {
  beforeEach(() => {
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(makeTierProgress())
    vi.mocked(getOwnerPartnerSites).mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
    })
    vi.mocked(getOwnerPartnerEarnings).mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
    })
  })

  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('shows rates for every referred site level alongside the freeze period and commission stats', async () => {
    vi.mocked(getOwnerPartnerOverview).mockResolvedValue(makePartnerOverview())
    const { tiers } = makeTierProgress()
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(
      makeTierProgress({
        tiers: [
          { ...tiers[0], partner_referral_rate: '0' },
          tiers[1],
          { ...tiers[2], partner_referral_rate: '3.123456' },
        ],
      })
    )

    renderWithQuery(<SitePartnerPanel closing={false} />)

    expect(
      await screen.findByText(/Diamond 0%.*Silver 5%.*Gold 3\.123456%/)
    ).toBeTruthy()
    expect(screen.queryByText(/10%/)).toBeNull()
    expect(
      screen.getByText(
        'Calculated hourly on the hour and released to your Earnings Wallet after a 7-day freeze period.'
      )
    ).toBeTruthy()

    const statSection = screen.getByRole('region', { name: 'Partner Referral' })
    expect(within(statSection).getByText('Pending applications')).toBeTruthy()
    expect(within(statSection).getByText('2')).toBeTruthy()
    expect(within(statSection).getByText('Frozen commission')).toBeTruthy()
    expect(within(statSection).getByText('$85.25')).toBeTruthy()

    expect(
      screen.getByText('https://main.example.com/partner?ref=PARTNER88')
    ).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Copy link' })).toBeTruthy()
    expect(
      screen.queryByRole('columnheader', { name: 'Net supply cost' })
    ).toBeNull()
  })

  it('shows the platform rate when there are no enabled levels and explains immediate hourly credit with no freeze', async () => {
    vi.mocked(getOwnerPartnerOverview).mockResolvedValue(
      makePartnerOverview({ freeze_days: 0 })
    )
    vi.mocked(getOwnerSiteTierProgress).mockResolvedValue(
      makeTierProgress({ tiers: [] })
    )

    renderWithQuery(<SitePartnerPanel closing={false} />)

    expect(await screen.findByText(/platform rate of 10%/i)).toBeTruthy()
    expect(
      screen.getByText(/credited directly to your Earnings Wallet each hour/i)
    ).toBeTruthy()
  })

  it('keeps the share link visible without quoting a fallback rate when levels cannot be loaded', async () => {
    vi.mocked(getOwnerPartnerOverview).mockResolvedValue(makePartnerOverview())
    vi.mocked(getOwnerSiteTierProgress).mockRejectedValue(new Error('offline'))

    renderWithQuery(<SitePartnerPanel closing={false} />)

    expect(
      await screen.findByRole('button', { name: 'Copy link' })
    ).toBeTruthy()
    expect(screen.queryByText(/10%/)).toBeNull()
  })

  it('shows unconfigured main site notice without rendering an invalid share link when share_url_configured is false', async () => {
    vi.mocked(getOwnerPartnerOverview).mockResolvedValue(
      makePartnerOverview({
        share_url_configured: false,
        share_url: 'https://invalid.example.com/partner?ref=PARTNER88',
      })
    )

    renderWithQuery(<SitePartnerPanel closing={false} />)

    expect(
      await screen.findByText(
        'Main site address is not configured yet. Please contact the administrator to obtain the full invitation link.'
      )
    ).toBeTruthy()
    expect(
      screen.queryByText('https://invalid.example.com/partner?ref=PARTNER88')
    ).toBeNull()
    expect(screen.queryByRole('button', { name: 'Copy link' })).toBeNull()
  })
})

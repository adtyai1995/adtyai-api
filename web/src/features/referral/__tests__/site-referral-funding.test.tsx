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
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api, getSelf } from '@/lib/api'

import type { SiteReferralView } from '../subsite-admin/api'
import { SiteReferralPanel } from '../subsite-admin/site-referral-panel'

const requestVerification = vi.hoisted(() =>
  vi.fn<() => Promise<{ proof_token: string } | null>>()
)

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  return {
    ...actual,
    api: { ...actual.api, get: vi.fn(), put: vi.fn() },
    getSelf: vi.fn(),
  }
})

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({ requestVerification, dialogProps: {} }),
  SecureVerificationDialog: () => null,
}))

vi.mock('@/hooks/use-draft-navigation', () => ({ useDraftNavigation: vi.fn() }))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, values?: Record<string, unknown>) =>
      values
        ? key.replaceAll(/\{\{(\w+)\}\}/g, (_, name) => String(values[name]))
        : key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

const policyURL = '/api/adty/site/referral'

function renderReferralSettings(policy: SiteReferralView) {
  vi.mocked(api.get).mockImplementation(async (path: string) => {
    if (path !== policyURL) throw new Error(`Unexpected request: ${path}`)
    return { data: { success: true, data: policy } }
  })
  vi.mocked(api.put).mockImplementation(async () => ({
    data: { success: true, data: {} },
  }))
  vi.mocked(getSelf).mockRejectedValue(
    new Error('No session refresh in this test')
  )

  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={queryClient}>
      <SiteReferralPanel siteId={12} />
    </QueryClientProvider>
  )
}

function referralPolicy(
  overrides: Partial<SiteReferralView> = {}
): SiteReferralView {
  return {
    revision: 1,
    observation_days: 7,
    min_usd: null,
    cny_rate: null,
    rate_configured: true,
    rate: '0.1',
    enabled: false,
    available_earnings_usd: '0',
    available_margin_usd: '0',
    available_funding_usd: '0',
    reserved_funding_usd: '0',
    funding_status: 'disabled',
    ...overrides,
  }
}

beforeEach(() => {
  requestVerification.mockResolvedValue({ proof_token: 'owner-proof' })
})

afterEach(() => {
  cleanup()
  vi.resetAllMocks()
})

it('blocks enabling without available funds but allows unrelated settings to save', async () => {
  renderReferralSettings(referralPolicy())
  const program = await screen.findByRole('switch', {
    name: 'Referral program',
  })
  expect(program.getAttribute('aria-disabled')).toBe('true')
  expect(screen.queryByLabelText('Pending coverage cap (USD)')).toBeNull()

  fireEvent.change(screen.getByLabelText('Default commission rate (%)'), {
    target: { value: '12' },
  })
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      policyURL,
      { expected_revision: 1, rate: '0.12' },
      { headers: { 'X-Security-Proof': 'owner-proof' } }
    )
  )
})

it('enables the program with positive funding and no legacy cap', async () => {
  renderReferralSettings(
    referralPolicy({ available_funding_usd: '0.00000001' })
  )
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('switch', { name: 'Referral program' })
  )
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      policyURL,
      { expected_revision: 1, enabled: true },
      { headers: { 'X-Security-Proof': 'owner-proof' } }
    )
  )
})

it('blocks enabling and resuming when the funding amount is missing', async () => {
  const noFunding = referralPolicy()
  delete noFunding.available_funding_usd
  renderReferralSettings(noFunding)
  expect(
    (
      await screen.findByRole('switch', { name: 'Referral program' })
    ).getAttribute('aria-disabled')
  ).toBe('true')

  cleanup()
  const pausedWithoutFunding = referralPolicy({
    enabled: true,
    funding_status: 'paused',
    funding_pause_reason: 'insufficient_funding',
  })
  delete pausedWithoutFunding.available_funding_usd
  renderReferralSettings(pausedWithoutFunding)
  const resume = await screen.findByRole<HTMLButtonElement>('button', {
    name: 'Resume new commissions',
  })
  expect(resume.disabled).toBe(true)
  await userEvent.setup().click(resume)
  expect(requestVerification).not.toHaveBeenCalled()
})

it('requires fresh verification to resume without submitting or overwriting other drafts', async () => {
  renderReferralSettings(
    referralPolicy({
      enabled: true,
      funding_status: 'paused',
      funding_pause_reason: 'insufficient_funding',
      available_earnings_usd: '1.00000001',
      available_margin_usd: '9',
      available_funding_usd: '10.00000001',
      reserved_funding_usd: '3',
    })
  )
  requestVerification.mockResolvedValueOnce(null)
  const user = userEvent.setup()
  const resume = await screen.findByRole('button', {
    name: 'Resume new commissions',
  })
  expect(screen.getByText('$10.00000001')).toBeTruthy()
  expect(screen.getByText('$1.00000001')).toBeTruthy()
  expect(screen.getByText('$9.00')).toBeTruthy()
  expect(screen.getByText('$3.00')).toBeTruthy()

  const rate = screen.getByLabelText<HTMLInputElement>(
    'Default commission rate (%)'
  )
  fireEvent.change(rate, { target: { value: '12' } })
  await user.click(resume)
  expect(api.put).not.toHaveBeenCalled()

  await user.click(resume)
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledExactlyOnceWith(
      `${policyURL}/enabled`,
      { enabled: true },
      { headers: { 'X-Security-Proof': 'owner-proof' } }
    )
  )
  expect(requestVerification).toHaveBeenLastCalledWith(
    expect.objectContaining({
      scope: 'site.owner.manage',
      context: { action: 'referral.config', target: 12 },
    })
  )
  expect(rate.value).toBe('12')
})

it('keeps restoration unavailable while the separate settlement hold remains', async () => {
  renderReferralSettings(
    referralPolicy({
      enabled: true,
      funding_status: 'paused',
      funding_pause_reason: 'settlement_hold',
      available_funding_usd: '10',
    })
  )
  const resume = await screen.findByRole<HTMLButtonElement>('button', {
    name: 'Resume new commissions',
  })
  expect(resume.disabled).toBe(true)
  await userEvent.setup().click(resume)
  expect(requestVerification).not.toHaveBeenCalled()
})

it('distinguishes pre-cutover legacy mode from funded mode and shows the Shanghai cutover time', async () => {
  renderReferralSettings(
    referralPolicy({
      enabled: true,
      funding_status: 'ready',
      funding_mode: 'pre_cutover',
      invite_funding_started_at_us: 0,
      available_funding_usd: '10',
    })
  )

  expect(await screen.findByText('Legacy mode (pre-cutover)')).toBeTruthy()
  expect(screen.queryByText('Enabled')).toBeNull()
  expect(
    screen.getByText(
      'Running in legacy pre-cutover mode without per-request commission funding reservations. Re-enabling after turning off activates funded reservations.'
    )
  ).toBeTruthy()
  expect(screen.queryByText(/Funded mode active since/)).toBeNull()

  cleanup()
  // 2026-12-16T00:00:00Z = 2026-12-16 08:00:00 Asia/Shanghai
  const cutoverUs = Date.UTC(2026, 11, 16, 0, 0, 0) * 1000
  renderReferralSettings(
    referralPolicy({
      enabled: true,
      funding_status: 'ready',
      funding_mode: 'funded',
      invite_funding_started_at_us: cutoverUs,
      available_funding_usd: '10',
    })
  )

  expect(await screen.findByText('Enabled')).toBeTruthy()
  expect(screen.queryByText('Legacy mode (pre-cutover)')).toBeNull()
  expect(
    screen.getByText(
      'Funded mode active since 2026-12-16 08:00:00 (Asia/Shanghai)'
    )
  ).toBeTruthy()
})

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
import { cleanup, render, screen } from '@testing-library/react'
import type { TFunction } from 'i18next'
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { ReferralSettings } from '../admin/api'
import {
  DEFAULT_FREEZE_DAYS,
  isValidRuleDraft,
  toDrafts,
} from '../admin/lib/settings'
import { AffiliateDetails } from '../public/components/affiliate-details'
import {
  isValidSiteObservationDays,
  siteCommissionStatusLabel,
} from '../subsite-admin/site-referral-helpers'
import type { ReferralPublicSettings } from '../types'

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

const identityT = ((key: string) => key) as unknown as TFunction

function makeAdminSettings(
  overrides: Partial<ReferralSettings> = {}
): ReferralSettings {
  return {
    enabled: true,
    default_rate: 15,
    cookie_ttl_days: 30,
    freeze_days: 7,
    min_withdraw_usd: 20,
    usdt_withdraw_fee: 1,
    withdraw_methods: ['usdt', 'alipay'],
    withdraw_usdt_networks: ['TRC20'],
    cancel_window_minutes: 30,
    withdraw_cny_rate: '7.2',
    withdraw_cny_rate_updated_at: 0,
    self_invite_window_days: 7,
    batch_register_threshold: 5,
    batch_register_window_hours: 24,
    ...overrides,
  }
}

function makePublicSettings(
  overrides: Partial<ReferralPublicSettings & { default_rate: number }> = {}
): ReferralPublicSettings & { default_rate: number } {
  return {
    enabled: true,
    default_rate: 15,
    freeze_days: 7,
    min_withdraw_usd: 20,
    usdt_withdraw_fee: 1,
    withdraw_methods: ['usdt', 'alipay'],
    withdraw_usdt_networks: ['TRC20'],
    cookie_ttl_days: 30,
    ...overrides,
  }
}

describe('referral freeze period pure helpers', () => {
  it('validates freeze_days rule drafts within the inclusive 0..90 integer range', () => {
    expect(isValidRuleDraft('freeze_days', '0')).toBe(true)
    expect(isValidRuleDraft('freeze_days', '7')).toBe(true)
    expect(isValidRuleDraft('freeze_days', ' 90 ')).toBe(true)

    expect(isValidRuleDraft('freeze_days', '-1')).toBe(false)
    expect(isValidRuleDraft('freeze_days', '91')).toBe(false)
    expect(isValidRuleDraft('freeze_days', '7.5')).toBe(false)
    expect(isValidRuleDraft('freeze_days', '')).toBe(false)
    expect(isValidRuleDraft('freeze_days', 'abc')).toBe(false)
  })

  it('normalizes freeze_days in toDrafts with fallback to DEFAULT_FREEZE_DAYS and zero floor', () => {
    expect(DEFAULT_FREEZE_DAYS).toBe(7)
    expect(toDrafts(makeAdminSettings({ freeze_days: 0 })).freeze_days).toBe(
      '0'
    )
    expect(toDrafts(makeAdminSettings({ freeze_days: 14 })).freeze_days).toBe(
      '14'
    )
    expect(toDrafts(makeAdminSettings({ freeze_days: -5 })).freeze_days).toBe(
      '0'
    )
    expect(
      toDrafts(
        makeAdminSettings({ freeze_days: undefined as unknown as number })
      ).freeze_days
    ).toBe('7')
    expect(
      toDrafts(makeAdminSettings({ freeze_days: null as unknown as number }))
        .freeze_days
    ).toBe('7')
  })

  it('validates site observation days within the inclusive 0..90 integer range', () => {
    expect(isValidSiteObservationDays('0')).toBe(true)
    expect(isValidSiteObservationDays('7')).toBe(true)
    expect(isValidSiteObservationDays('90')).toBe(true)

    expect(isValidSiteObservationDays('-1')).toBe(false)
    expect(isValidSiteObservationDays('91')).toBe(false)
    expect(isValidSiteObservationDays('3.5')).toBe(false)
    expect(isValidSiteObservationDays('')).toBe(false)
    expect(isValidSiteObservationDays('nan')).toBe(false)
  })

  it('maps site commission statuses covered and pending to freeze and settling labels', () => {
    expect(siteCommissionStatusLabel(identityT, 'covered')).toBe(
      'In freeze period'
    )
    expect(siteCommissionStatusLabel(identityT, 'pending')).toBe('Settling')
    expect(siteCommissionStatusLabel(identityT, 'available')).toBe(
      'Withdrawable'
    )
    expect(siteCommissionStatusLabel(identityT, '')).toBe('-')
  })
})

describe('AffiliateDetails freeze period copy', () => {
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('displays 7-day freeze period copy in steps and rules when freeze_days is 7', () => {
    render(
      <AffiliateDetails settings={makePublicSettings({ freeze_days: 7 })} />
    )

    expect(
      screen.getByText(
        'You get 15% of their actual paid-principal consumption, settled hourly on the hour and frozen for 7 days before auto-releasing to withdrawable balance.'
      )
    ).toBeTruthy()
    expect(
      screen.getByText(
        'Commissions settle hourly on the hour and are frozen for 7 days before automatically becoming withdrawable.'
      )
    ).toBeTruthy()
    expect(screen.queryByText(/with no freeze/i)).toBeNull()
  })

  it('displays immediate no-freeze copy in steps and rules when freeze_days is 0', () => {
    render(
      <AffiliateDetails settings={makePublicSettings({ freeze_days: 0 })} />
    )

    expect(
      screen.getByText(
        'You get 15% of their actual paid-principal consumption, settled hourly on the hour with no freeze.'
      )
    ).toBeTruthy()
    expect(
      screen.getByText(
        'Commissions settle hourly on the hour and become withdrawable immediately with no freeze.'
      )
    ).toBeTruthy()
    expect(screen.queryByText(/frozen for/i)).toBeNull()
  })
})

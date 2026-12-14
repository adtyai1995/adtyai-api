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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { createInstance } from 'i18next'
import { afterEach, describe, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh-console.json'

import {
  siteWalletLedgerTypeLabel,
  type SiteWalletLedgerPage,
} from '../site-wallet-labels'
import { SiteWalletLedger } from '../site-wallet-ledger'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

describe('SiteWalletLedger defense-in-depth wallet kind filter', () => {
  afterEach(() => {
    cleanup()
  })

  it.each([
    [
      'en',
      'site_close_negative_settle',
      'Site-close negative balance settlement',
    ],
    ['zhCN', 'site_close_negative_settle', '关站尾账负额抵扣'],
    [
      'en',
      'principal_account_delete_forfeit',
      'Account deletion principal forfeiture',
    ],
    ['zhCN', 'principal_account_delete_forfeit', '账号注销本金核销'],
  ])(
    'renders %s wallet type %s as a readable label',
    async (language, type, label) => {
      const instance = createInstance()
      await instance.init({
        lng: language,
        fallbackLng: 'en',
        resources: { en, zhCN: zh },
      })
      expect(siteWalletLedgerTypeLabel(instance.t, type)).toBe(label)
    }
  )

  it('filters out operating wallet rows when only earnings and margin are allowed', async () => {
    const page: SiteWalletLedgerPage = {
      total: 3,
      page: 1,
      page_size: 20,
      items: [
        {
          id: 1,
          site_id: 10,
          wallet_id: 100,
          wallet_kind: 'operating',
          delta: '100.00',
          hold_delta: '0',
          balance_before: '0.00',
          balance_after: '100.00',
          type: 'principal_credit',
          ref_type: 'order',
          ref_id: 'SECRET-OP-ROW',
          reason: 'operating',
          operator_id: 0,
          allow_overdraft: false,
          created_at: 1_700_000_000,
        },
        {
          id: 2,
          site_id: 10,
          wallet_id: 101,
          wallet_kind: 'earnings',
          delta: '12.50',
          hold_delta: '0',
          balance_before: '0.00',
          balance_after: '12.50',
          type: 'site_earning_settlement',
          ref_type: 'settlement',
          ref_id: 'VISIBLE-EARNINGS-ROW',
          reason: 'earnings',
          operator_id: 0,
          allow_overdraft: false,
          created_at: 1_700_000_100,
        },
        {
          id: 3,
          site_id: 10,
          wallet_id: 102,
          wallet_kind: 'margin',
          delta: '50.00',
          hold_delta: '0',
          balance_before: '0.00',
          balance_after: '50.00',
          type: 'margin_topup',
          ref_type: 'order',
          ref_id: 'VISIBLE-MARGIN-ROW',
          reason: 'margin',
          operator_id: 0,
          allow_overdraft: false,
          created_at: 1_700_000_200,
        },
      ],
    }

    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    render(
      <QueryClientProvider client={client}>
        <SiteWalletLedger
          label='Owner Ledger'
          queryKey={['test-site-wallet-ledger']}
          kinds={['earnings', 'margin']}
          fetchPage={() => Promise.resolve(page)}
        />
      </QueryClientProvider>
    )

    await waitFor(() => {
      expect(screen.getByText('VISIBLE-EARNINGS-ROW')).toBeTruthy()
      expect(screen.getByText('VISIBLE-MARGIN-ROW')).toBeTruthy()
    })

    expect(screen.queryByText('SECRET-OP-ROW')).toBeNull()
    expect(screen.queryByText('Operating wallet')).toBeNull()
  })

  it('shows margin_root_debit reason to owners while hiding internal reasons, and shows all reasons to admins (NEW-P2-12)', async () => {
    const page: SiteWalletLedgerPage = {
      total: 2,
      page: 1,
      page_size: 20,
      items: [
        {
          id: 11,
          site_id: 10,
          wallet_id: 102,
          wallet_kind: 'margin',
          delta: '-25.00',
          hold_delta: '0',
          balance_before: '100.00',
          balance_after: '75.00',
          type: 'margin_root_debit',
          ref_type: 'root_margin_debit',
          ref_id: 'debit-key-1',
          reason: 'Chargeback settlement adjustment',
          operator_id: 1,
          operator_username: 'root_admin',
          allow_overdraft: false,
          created_at: 1_700_000_300,
        },
        {
          id: 12,
          site_id: 10,
          wallet_id: 101,
          wallet_kind: 'earnings',
          delta: '10.00',
          hold_delta: '0',
          balance_before: '0.00',
          balance_after: '10.00',
          type: 'site_earning_settlement',
          ref_type: 'settlement',
          ref_id: 'settle-1',
          reason: 'INTERNAL-SYSTEM-NOTE',
          operator_id: 1,
          operator_username: 'root_admin',
          allow_overdraft: false,
          created_at: 1_700_000_400,
        },
      ],
    }

    const ownerClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={ownerClient}>
        <SiteWalletLedger
          label='Owner Margin Ledger'
          queryKey={['test-reason-owner']}
          kinds={['earnings', 'margin']}
          fetchPage={() => Promise.resolve(page)}
        />
      </QueryClientProvider>
    )

    await waitFor(() => {
      expect(screen.getByText('Chargeback settlement adjustment')).toBeTruthy()
    })
    expect(screen.queryByText('INTERNAL-SYSTEM-NOTE')).toBeNull()
    expect(screen.queryByText(/root_admin/)).toBeNull()

    cleanup()

    const adminClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={adminClient}>
        <SiteWalletLedger
          label='Admin Ledger'
          queryKey={['test-reason-admin']}
          kinds={['earnings', 'margin']}
          showOperator
          fetchPage={() => Promise.resolve(page)}
        />
      </QueryClientProvider>
    )

    await waitFor(() => {
      expect(screen.getByText('Chargeback settlement adjustment')).toBeTruthy()
      expect(screen.getByText('INTERNAL-SYSTEM-NOTE')).toBeTruthy()
    })
  })
})

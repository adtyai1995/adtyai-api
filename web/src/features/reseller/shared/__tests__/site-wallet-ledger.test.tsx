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
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { SiteWalletLedgerPage } from '../site-wallet-labels'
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
})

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
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { UserLedgerDialog } from '../components/user-ledger-dialog'
import { UserQuotaDialog } from '../components/user-quota-dialog'

vi.mock('../components/users-context', () => ({
  useUsers: () => ({
    requestVerification: async () => ({ proof_token: 'quota-proof' }),
    verificationActive: false,
  }),
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}))

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn(), warning: vi.fn() },
}))

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

it('shows the new adjustment when reopening a recently viewed ledger after success', async () => {
  const entry = {
    id: 1,
    user_id: 101,
    type: 'manual_adjust',
    delta_quota: 500_000,
    balance_before: 0,
    balance_after: 500_000,
    reason: 'Previous adjustment',
    ref_id: 'ORD-OLD',
    operator_id: 1,
    created_at: 1_700_000_000,
  }
  let entries = [entry]
  vi.spyOn(api, 'get').mockImplementation(async () => ({
    data: { success: true, data: { total: entries.length, items: entries } },
  }))
  vi.spyOn(api, 'post').mockImplementation(async () => {
    entries = [
      {
        ...entry,
        id: 2,
        balance_before: 500_000,
        balance_after: 1_000_000,
        reason: 'New adjustment',
        ref_id: 'ORD-NEW',
      },
      entry,
    ]
    return { data: { success: true, data: { quota: 1_000_000 } } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: 10_000 } },
  })
  const onSuccess = vi.fn()
  const view = (adjusting: boolean) => (
    <QueryClientProvider client={client}>
      <UserQuotaDialog
        open={adjusting}
        onOpenChange={vi.fn()}
        userId={101}
        currentQuota={500_000}
        onSuccess={onSuccess}
      />
      <UserLedgerDialog open={!adjusting} onOpenChange={vi.fn()} userId={101} />
    </QueryClientProvider>
  )
  const { rerender } = render(view(false))
  expect(await screen.findByText('Previous adjustment')).toBeTruthy()

  rerender(view(true))
  fireEvent.change(
    await screen.findByPlaceholderText('Enter amount in {{currency}}'),
    {
      target: { value: '1' },
    }
  )
  fireEvent.change(screen.getByLabelText('Original order'), {
    target: { value: 'ORD-NEW' },
  })
  fireEvent.change(screen.getByLabelText('Funding source'), {
    target: { value: 'platform_correction' },
  })
  fireEvent.change(screen.getByLabelText('Reason (admins only)'), {
    target: { value: 'New adjustment' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(onSuccess).toHaveBeenCalledTimes(1))

  rerender(view(false))
  expect(await screen.findByText('New adjustment')).toBeTruthy()
})

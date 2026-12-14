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
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { CreateTeamForm } from '../admin/components/create-team-form'
import { TeamTopupSection } from '../workspace/team-topup-section'

const { getTopupInfoMock, postMock, quoteTopupMock } = vi.hoisted(() => ({
  getTopupInfoMock: vi.fn(),
  postMock: vi.fn(),
  quoteTopupMock: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  api: { post: postMock },
}))

vi.mock('@/features/wallet/adty/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/wallet/adty/api')>()),
  getAdtyTopupInfo: getTopupInfoMock,
  quoteAdtyTopup: quoteTopupMock,
}))

vi.mock('@/features/auth/secure-verification', () => ({
  SecureVerificationDialog: () => null,
  useSecureVerification: () => ({ dialogProps: {} }),
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

function renderWithQuery(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>)
}

beforeEach(() => {
  vi.stubGlobal('crypto', {
    getRandomValues: globalThis.crypto.getRandomValues.bind(globalThis.crypto),
  })
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.resetAllMocks()
})

it('creates a team without randomUUID and reuses its idempotency key on retry', async () => {
  const submit = vi
    .fn()
    .mockRejectedValueOnce(new Error('Temporary failure'))
    .mockResolvedValueOnce({ id: 9, name: 'Alpha' })

  renderWithQuery(
    <CreateTeamForm
      scope='owner'
      loadOwnerCustomers={async () => ({
        page: 1,
        page_size: 20,
        total: 1,
        items: [
          {
            id: 12,
            username: 'leader',
            status: 1,
            email: '',
            group: 'default',
            created_at: 1,
            reviewed: false,
          },
        ],
      })}
      onSubmitTeam={submit}
    />
  )

  await screen.findByRole('option', { name: /leader/ })
  fireEvent.change(screen.getByLabelText('Leader'), { target: { value: '12' } })
  fireEvent.change(screen.getByLabelText('Team name'), {
    target: { value: 'Alpha' },
  })
  const create = screen.getByRole('button', { name: 'Create team' })
  fireEvent.click(create)
  await waitFor(() => expect(submit).toHaveBeenCalledTimes(1))
  await waitFor(() => expect(create.hasAttribute('disabled')).toBe(false))
  fireEvent.click(create)

  expect(await screen.findByText(/Team created.*Alpha/)).toBeTruthy()
  expect(submit.mock.calls[0]?.[1]).toMatch(/^[0-9a-f]{32}$/)
  expect(submit.mock.calls[1]).toEqual(submit.mock.calls[0])
})

it('creates a team top-up without randomUUID and reuses its idempotency key on retry', async () => {
  getTopupInfoMock.mockResolvedValue({
    min_topup: 1,
    scenes: [
      {
        key: 'team_topup',
        name: 'Team top-up',
        min_usd: '1',
        max_usd: '1000',
        methods: [
          { id: 'usdt', kind: 'usdt', available: true, label: 'Test USDT' },
        ],
      },
    ],
  })
  quoteTopupMock.mockResolvedValue({
    available: true,
    quote: { face_usd: '10', pay_amount: '10', pay_currency: 'USDT' },
  })
  const order = { trade_no: 'team-checkout' }
  postMock
    .mockRejectedValueOnce(new Error('Temporary failure'))
    .mockResolvedValueOnce({ data: { success: true, data: order } })
  const onCheckoutCreated = vi.fn()
  const onError = vi.fn()

  renderWithQuery(
    <TeamTopupSection
      team={{
        team_id: 77,
        name: 'Alpha Team',
        role: 'leader',
        shared_quota: 0,
        status: 'active',
      }}
      pending={false}
      pendingOrdersError={false}
      onRetryPendingOrders={vi.fn()}
      activePendingOrders={[]}
      onRun={async (action) => {
        try {
          await action()
        } catch (error) {
          onError(error)
        }
      }}
      onCheckoutCreated={onCheckoutCreated}
      onResumeOrder={vi.fn()}
      onCancelOrder={vi.fn()}
    />
  )

  fireEvent.change(screen.getByLabelText('Team top-up'), {
    target: { value: '10' },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Test USDT' }))
  const topup = screen.getByRole('button', { name: 'Team top-up' })
  await waitFor(() => expect(topup.hasAttribute('disabled')).toBe(false))
  fireEvent.click(topup)

  await waitFor(() => expect(onError).toHaveBeenCalledTimes(1))
  expect(postMock).toHaveBeenCalledTimes(1)
  fireEvent.click(topup)

  await waitFor(() => expect(onCheckoutCreated).toHaveBeenCalledWith(order))
  expect(postMock.mock.calls[0]?.[0]).toBe('/api/adty/teams/77/topups')
  expect(postMock.mock.calls[0]?.[2]?.headers['Idempotency-Key']).toMatch(
    /^[0-9a-f]{32}$/
  )
  expect(postMock.mock.calls[1]).toEqual(postMock.mock.calls[0])
})

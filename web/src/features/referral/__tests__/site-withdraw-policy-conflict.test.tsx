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

import { useAuthStore } from '@/stores/auth-store'

import {
  adminReferralKeys,
  getReferralSettings,
  saveReferralSettings,
} from '../admin/api'
import { SettingsPanel } from '../admin/components/settings-panel'
import {
  getOwnerSiteReferral,
  saveOwnerSiteReferral,
} from '../subsite-admin/api'
import { SiteReferralPanel } from '../subsite-admin/site-referral-panel'

vi.mock('../subsite-admin/api', () => ({
  getOwnerSiteReferral: vi.fn(),
  saveOwnerSiteReferral: vi.fn(),
}))
vi.mock('../admin/api', async (loadOriginal) => ({
  ...(await loadOriginal<typeof import('../admin/api')>()),
  getReferralSettings: vi.fn(),
  saveReferralSettings: vi.fn(),
}))
const requestVerification = vi.hoisted(() =>
  vi.fn(async () => ({ proof_token: 'site-proof' }))
)
vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification,
    dialogProps: {},
  }),
  SecureVerificationDialog: () => null,
}))
vi.mock('@/lib/handle-server-error', () => ({ handleServerError: vi.fn() }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (text: string, args?: Record<string, string>) =>
      text.replaceAll(/\{\{(\w+)\}\}/g, (_, key: string) => args?.[key] ?? ''),
  }),
}))
afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  useAuthStore.getState().auth.reset()
})

const initial = {
  enabled: true,
  default_rate: 10,
  cookie_ttl_days: 30,
  freeze_days: 7,
  min_withdraw_usd: 1,
  withdraw_methods: ['usdt'],
  withdraw_usdt_networks: ['TRC20', 'BEP20'],
  cancel_window_minutes: 30,
  withdraw_cny_rate: '',
  withdraw_cny_rate_updated_at: 0,
  self_invite_window_days: 1,
  batch_register_threshold: 5,
  batch_register_window_hours: 1,
  usdt_network_fees: { TRC20: '1', BEP20: '2' },
}

function renderMainSettings() {
  useAuthStore.getState().auth.setUser({ id: 21, username: 'root', role: 100 })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <SettingsPanel canWrite />
    </QueryClientProvider>
  )
  return client
}

it('keeps the first edited price across background refresh and reloads the committed price on conflict', async () => {
  vi.mocked(getReferralSettings)
    .mockResolvedValueOnce(initial)
    .mockResolvedValue({
      ...initial,
      usdt_network_fees: { TRC20: '3', BEP20: '4' },
    })
  vi.mocked(saveReferralSettings).mockRejectedValue({
    response: { status: 409 },
  })
  const client = renderMainSettings()
  const trc = await screen.findByLabelText<HTMLInputElement>(
    'TRC20 withdrawal fee (USDT)'
  )
  fireEvent.change(trc, { target: { value: '5' } })
  await client.invalidateQueries({ queryKey: adminReferralKeys.settings })
  await screen.findByDisplayValue('4')
  expect(trc.value).toBe('5')
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() =>
    expect(saveReferralSettings).toHaveBeenCalledWith(
      expect.objectContaining({
        usdt_network_fee_changes: { TRC20: '5' },
        expected_usdt_network_fees: { TRC20: '1' },
      }),
      'site-proof'
    )
  )
  await waitFor(() => expect(trc.value).toBe('3'))
  fireEvent.change(trc, { target: { value: '6' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() =>
    expect(saveReferralSettings).toHaveBeenLastCalledWith(
      expect.objectContaining({
        usdt_network_fee_changes: { TRC20: '6' },
        expected_usdt_network_fees: { TRC20: '3' },
      }),
      'site-proof'
    )
  )
})

it.each([true, false])(
  'preserves other chain drafts while resolving a conflicted fee (keep draft: %s)',
  async (keepDraft) => {
    vi.mocked(getReferralSettings)
      .mockResolvedValueOnce(initial)
      .mockResolvedValue({
        ...initial,
        usdt_network_fees: { TRC20: '3', BEP20: '2' },
      })
    vi.mocked(saveReferralSettings)
      .mockRejectedValueOnce({ response: { status: 409 } })
      .mockResolvedValue(initial)
    renderMainSettings()
    const trc = await screen.findByLabelText<HTMLInputElement>(
      'TRC20 withdrawal fee (USDT)'
    )
    const bep = screen.getByLabelText<HTMLInputElement>(
      'BEP20 withdrawal fee (USDT)'
    )
    fireEvent.change(trc, { target: { value: '5' } })
    fireEvent.change(bep, { target: { value: '7' } })
    const save = screen.getByRole<HTMLButtonElement>('button', {
      name: 'Save Changes',
    })
    fireEvent.click(save)
    await waitFor(() => expect(trc.value).toBe('3'))
    expect(bep.value).toBe('7')
    expect(screen.getByRole('alert').textContent).toContain('TRC20')
    expect(save.disabled).toBe(true)
    fireEvent.click(
      screen.getByRole('button', {
        name: keepDraft ? 'Use my fee' : 'Keep saved fee',
      })
    )
    fireEvent.click(save)
    await waitFor(() =>
      expect(saveReferralSettings).toHaveBeenLastCalledWith(
        expect.objectContaining({
          usdt_network_fee_changes: keepDraft
            ? { TRC20: '5', BEP20: '7' }
            : { BEP20: '7' },
          expected_usdt_network_fees: keepDraft
            ? { TRC20: '3', BEP20: '2' }
            : { BEP20: '2' },
        }),
        'site-proof'
      )
    )
  }
)

it('validates plain fee decimals before requesting verification', async () => {
  vi.mocked(getReferralSettings).mockResolvedValue(initial)
  vi.mocked(saveReferralSettings).mockResolvedValue(initial)
  renderMainSettings()
  const trc = await screen.findByLabelText<HTMLInputElement>(
    'TRC20 withdrawal fee (USDT)'
  )
  const save = screen.getByRole<HTMLButtonElement>('button', {
    name: 'Save Changes',
  })
  for (const value of [
    '1e-6',
    '1000000000000',
    '0.0000001',
    '0.00000001',
    '-1',
  ]) {
    fireEvent.change(trc, { target: { value } })
    expect(save.disabled).toBe(true)
    if (!save.form) throw new Error('Expected a settings form')
    fireEvent.submit(save.form)
    expect(requestVerification).not.toHaveBeenCalled()
  }
  for (const value of ['0.000001', '999999999999.999999', '', '0']) {
    fireEvent.change(trc, { target: { value } })
    expect(save.disabled).toBe(false)
    fireEvent.click(save)
    await waitFor(() =>
      expect(saveReferralSettings).toHaveBeenLastCalledWith(
        expect.objectContaining({
          usdt_network_fee_changes: { TRC20: value },
        }),
        'site-proof'
      )
    )
    await waitFor(() => expect(trc.value).toBe('1'))
  }
})

it('preserves unrelated subsite drafts and confirms a concurrent fee edit before saving', async () => {
  const initial = {
    revision: 7,
    rate: '0.1',
    rate_configured: true,
    min_usd: '10',
    cny_rate: null,
    observation_days: 7,
    withdraw_methods: ['usdt'],
    withdraw_usdt_networks: ['TRC20', 'BEP20', 'POLYGON'],
    usdt_network_fees: { TRC20: '1', BEP20: '2', POLYGON: '1' },
  }
  vi.mocked(getOwnerSiteReferral)
    .mockResolvedValueOnce(initial)
    .mockResolvedValue({
      ...initial,
      revision: 8,
      withdraw_usdt_networks: ['BEP20', 'POLYGON'],
      usdt_network_fees: { TRC20: '5', BEP20: '4', POLYGON: '1' },
    })
  vi.mocked(saveOwnerSiteReferral)
    .mockRejectedValueOnce({ response: { status: 409 } })
    .mockResolvedValue(undefined)
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <SiteReferralPanel siteId={12} />
    </QueryClientProvider>
  )
  const bepFee = await screen.findByLabelText<HTMLInputElement>(
    'BEP20 withdrawal fee (USDT)'
  )
  const polygonFee = screen.getByLabelText<HTMLInputElement>(
    'Polygon withdrawal fee (USDT)'
  )
  const commission = screen.getByLabelText<HTMLInputElement>(
    'Default commission rate (%)'
  )
  fireEvent.change(bepFee, { target: { value: '3' } })
  fireEvent.change(polygonFee, { target: { value: '6' } })
  fireEvent.change(commission, { target: { value: '12' } })
  const save = screen.getByRole<HTMLButtonElement>('button', {
    name: 'Save Changes',
  })
  fireEvent.click(save)
  await waitFor(() =>
    expect(saveOwnerSiteReferral).toHaveBeenCalledWith(
      expect.objectContaining({ expected_revision: 7 }),
      'site-proof'
    )
  )
  await waitFor(() => expect(bepFee.value).toBe('4'))
  expect(polygonFee.value).toBe('6')
  expect(commission.value).toBe('12')
  expect(save.disabled).toBe(true)
  expect(screen.getByRole('alert').textContent).toContain('BEP20')
  fireEvent.click(screen.getByRole('button', { name: 'Use my fee' }))
  expect(bepFee.value).toBe('3')
  fireEvent.click(save)
  await waitFor(() =>
    expect(saveOwnerSiteReferral).toHaveBeenLastCalledWith(
      expect.objectContaining({
        expected_revision: 8,
        rate: '0.12',
        withdraw_usdt_networks: ['BEP20', 'POLYGON'],
        usdt_network_fees: { TRC20: '5', BEP20: '3', POLYGON: '6', XLAYER: '' },
      }),
      'site-proof'
    )
  )
})

it('reverts invalid unsaved fee drafts when unchecking a chain or disabling USDT in main settings', async () => {
  vi.mocked(getReferralSettings).mockResolvedValue({
    ...initial,
    usdt_network_fees: {
      TRC20: '1',
      BEP20: '2',
      POLYGON: '0.00000001',
    },
  })
  vi.mocked(saveReferralSettings).mockResolvedValue({
    ...initial,
    withdraw_usdt_networks: ['BEP20'],
  })
  renderMainSettings()
  const trc = await screen.findByLabelText<HTMLInputElement>(
    'TRC20 withdrawal fee (USDT)'
  )
  const save = screen.getByRole<HTMLButtonElement>('button', {
    name: 'Save Changes',
  })
  // Disabled POLYGON with a saved legacy 8-decimal fee must not lock Save.
  expect(save.disabled).toBe(false)

  // Enter >6 decimal places on enabled TRC20 -> locks Save, then uncheck TRC20 -> reverts & unlocks.
  fireEvent.change(trc, { target: { value: '0.0000001' } })
  expect(save.disabled).toBe(true)
  fireEvent.click(screen.getByRole('checkbox', { name: 'TRC20' }))
  expect(save.disabled).toBe(false)
  expect(trc.value).toBe('1')
  fireEvent.click(save)
  await waitFor(() =>
    expect(saveReferralSettings).toHaveBeenCalledWith(
      expect.not.objectContaining({
        usdt_network_fee_changes: expect.anything(),
      }),
      'site-proof'
    )
  )

  // Re-check TRC20, enter invalid fee, then disable USDT -> reverts & unlocks.
  await waitFor(() => expect(trc.disabled).toBe(true))
  fireEvent.click(screen.getByRole('checkbox', { name: 'TRC20' }))
  expect(trc.disabled).toBe(false)
  fireEvent.change(trc, { target: { value: '0.0000001' } })
  expect(save.disabled).toBe(true)
  fireEvent.click(screen.getByRole('checkbox', { name: 'USDT' }))
  expect(save.disabled).toBe(false)
})

it('enforces 6-decimal fee validation and resets invalid drafts on uncheck in subsite referral settings', async () => {
  const siteInitial = {
    revision: 3,
    rate: '0.1',
    rate_configured: true,
    min_usd: '10',
    cny_rate: null,
    observation_days: 7,
    withdraw_methods: ['usdt'],
    withdraw_usdt_networks: ['TRC20', 'BEP20'],
    usdt_network_fees: { TRC20: '1', BEP20: '2', POLYGON: '0.00000001' },
  }
  vi.mocked(getOwnerSiteReferral).mockResolvedValue(siteInitial)
  vi.mocked(saveOwnerSiteReferral).mockResolvedValue(undefined)
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <SiteReferralPanel siteId={12} />
    </QueryClientProvider>
  )
  const trc = await screen.findByLabelText<HTMLInputElement>(
    'TRC20 withdrawal fee (USDT)'
  )
  const save = screen.getByRole<HTMLButtonElement>('button', {
    name: 'Save Changes',
  })

  // 7-decimal edit on enabled chain must lock Save.
  fireEvent.change(trc, { target: { value: '0.0000001' } })
  expect(save.disabled).toBe(true)
  expect(screen.getByRole('alert').textContent).toContain('6 decimal places')

  // Unchecking TRC20 reverts the invalid draft and unlocks Save (dirty via network change).
  fireEvent.click(screen.getByRole('checkbox', { name: 'TRC20' }))
  expect(trc.value).toBe('1')
  expect(save.disabled).toBe(false)

  // Re-check TRC20, enter invalid draft, disable USDT -> reverts & unlocks.
  fireEvent.click(screen.getByRole('checkbox', { name: 'TRC20' }))
  fireEvent.change(trc, { target: { value: '0.0000001' } })
  expect(save.disabled).toBe(true)
  fireEvent.click(screen.getByRole('checkbox', { name: 'USDT' }))
  expect(save.disabled).toBe(false)
})

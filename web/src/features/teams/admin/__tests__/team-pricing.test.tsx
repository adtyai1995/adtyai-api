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
import '@testing-library/jest-dom/vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import i18next from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { setAuthQueryData } from '@/hooks/use-auth-query'
import { createI18nOptions } from '@/i18n/init-options'
import { api } from '@/lib/api'

import { teamAdminKeys } from '../api'
import { TeamDetailSheet } from '../components/team-detail-sheet'

const client = new QueryClient({
  defaultOptions: { queries: { retry: false } },
})
const key = teamAdminKeys.detail('root', 1)
const ok = (data: unknown) => ({ data: { success: true, data } })
const pricing = {
  team_id: 1,
  site_id: 0,
  version: 3,
  site_status: 'active',
  cost_factor: '1',
  default_pay_ratio: '0.8',
  group_pay_ratios: { fast: '0.7', retired: '0.9' },
  pricing_groups: [
    { id: 'fast', names: { en: 'Fast', 'zh-CN': '快速' }, base_ratio: '1.5' },
    { id: 'local', names: {}, base_ratio: '0.5' },
  ],
}
const team = {
  id: 1,
  name: 'Alpha',
  site_id: 0,
  status: 'active',
  discount: '0.8',
  pricing,
  members: [],
  keys: [],
  active_keys: 0,
  active_members: 0,
  shared_quota: 0,
}

async function openTeam() {
  const i18n = i18next.createInstance()
  await i18n.init(
    createI18nOptions('en', {
      en: { translation: {} },
      zhCN: { translation: {} },
    })
  )
  const sheet = (id: number) => (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TeamDetailSheet scope='root' teamId={id} onOpenChange={vi.fn()} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  const view = render(sheet(1))
  return { switchTo: (id: number) => view.rerender(sheet(id)), i18n }
}

async function confirmSave() {
  vi.spyOn(api, 'get').mockResolvedValueOnce(
    ok({ methods: [{ method: 'password', available: true }] })
  )
  vi.spyOn(api, 'post').mockResolvedValueOnce(
    ok({
      proof_token: 'test-proof',
      scope: 'adty.admin.pricing_policy',
      method: 'password',
      expires_at: Date.now() / 1000 + 60,
    })
  )
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  fireEvent.change(
    await screen.findByLabelText('Password', { selector: 'input' }),
    { target: { value: 'test' } }
  )
  fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
  await waitFor(() => expect(api.put).toHaveBeenCalled())
}

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
})

it('keeps the next team’s draft and save action independent of a late PUT', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(ok(team))
  let finish!: () => void
  const pending = new Promise<void>((resolve) => {
    finish = resolve
  })
  vi.spyOn(api, 'put').mockImplementation(async () => {
    await pending
    return ok({ ...pricing, version: 4, default_pay_ratio: '0.6' })
  })
  const { switchTo } = await openTeam()
  fireEvent.change(await screen.findByLabelText('Team Discount Ratio'), {
    target: { value: '0.6' },
  })
  await confirmSave()
  vi.mocked(api.get).mockResolvedValue(
    ok({ ...team, id: 2, name: 'Beta', pricing: { ...pricing, team_id: 2 } })
  )
  switchTo(2)
  await screen.findByText('Beta #2')
  fireEvent.change(screen.getByLabelText('Team Discount Ratio'), {
    target: { value: '0.4' },
  })
  expect.soft(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  finish()
  await waitFor(() => expect(client.isMutating()).toBe(0))
  expect(screen.getByLabelText('Team Discount Ratio')).toHaveValue(0.4)
  expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
})

it('previews the draft for the target site and clears only the inherited override', async () => {
  const subsite = {
    ...pricing,
    site_id: 9,
    cost_factor: '0.8',
    default_pay_ratio: '1.1',
    group_pay_ratios: { fast: '1.5', retired: '2' },
  }
  vi.spyOn(api, 'get').mockResolvedValue(
    ok({ ...team, site_id: 9, pricing: subsite })
  )
  const put = vi.spyOn(api, 'put').mockResolvedValue(
    ok({
      ...subsite,
      version: 4,
      default_pay_ratio: '1.25',
      group_pay_ratios: { retired: '2' },
    })
  )
  const { i18n } = await openTeam()
  const group = await screen.findByLabelText('Fast')
  expect(screen.getAllByRole('spinbutton')).toHaveLength(3)
  expect(screen.getByLabelText('local')).toHaveAttribute('placeholder', '1.1')
  expect(screen.getByText('Effective team multiplier: 1.8x')).toBeVisible()
  await act(async () => {
    await i18n.changeLanguage('zhCN')
  })
  expect(screen.getByLabelText('快速')).toBe(group)
  fireEvent.change(screen.getByLabelText('Supply Price Multiplier'), {
    target: { value: '1.2500' },
  })
  fireEvent.change(group, { target: { value: '' } })
  expect(group).toHaveAttribute('placeholder', '1.2500')
  expect(screen.getAllByText('Inherit default: 1.2500x')).toHaveLength(2)
  expect(screen.getByText('Effective team multiplier: 1.5x')).toBeVisible()
  await confirmSave()
  expect(put).toHaveBeenCalledWith(
    '/api/adty/admin/teams/1/pricing',
    {
      default_pay_ratio: '1.2500',
      group_pay_ratios: { fast: '0' },
      expected_version: 3,
    },
    expect.objectContaining({ singleUseAuthorization: true })
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  )
  expect(screen.getByLabelText('快速')).toHaveAttribute('placeholder', '1.25')
  expect(screen.getByLabelText('快速')).toHaveValue(null)
})

it('keeps small nonzero team prices and high-precision group ratios visible', async () => {
  const pricingGroups = [
    { id: 'precise', names: {}, base_ratio: '1.23456789' },
    { id: 'small', names: {}, base_ratio: '0.0001' },
  ]
  vi.spyOn(api, 'get').mockResolvedValue(
    ok({ ...team, pricing: { ...pricing, pricing_groups: pricingGroups } })
  )
  await openTeam()
  fireEvent.change(await screen.findByLabelText('Team Discount Ratio'), {
    target: { value: '0.0001' },
  })
  expect(
    screen.getByText('Effective team multiplier: 0.000123456789x')
  ).toBeVisible()
  expect(
    screen.getByText('Effective team multiplier: 0.00000001x')
  ).toBeVisible()
})

it('keeps unsaved main-site prices across refreshes and blocks a stale version until discarded', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(ok(team))
  await openTeam()
  fireEvent.change(await screen.findByLabelText('Team Discount Ratio'), {
    target: { value: '0.6' },
  })
  setAuthQueryData(client, key, { ...team, name: 'Renamed', discount: '0.9' })
  await screen.findByText('Renamed #1')
  expect(screen.getByLabelText('Team Discount Ratio')).toHaveValue(0.6)
  await waitFor(() =>
    expect(screen.getByText('Effective team multiplier: 0.3x')).toBeVisible()
  )
  setAuthQueryData(client, key, {
    ...team,
    pricing: { ...pricing, version: 4, default_pay_ratio: '0.5' },
  })
  const discard = await screen.findByRole('button', { name: 'Discard changes' })
  expect(screen.getByLabelText('Team Discount Ratio')).toHaveValue(0.6)
  expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  fireEvent.click(discard)
  expect(screen.getByLabelText('Team Discount Ratio')).toHaveValue(0.5)
})

it('distinguishes missing pricing groups from an empty list and makes a closing site read-only for Root', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce(
      ok({ ...team, pricing: { ...pricing, pricing_groups: null } })
    )
    .mockResolvedValue(
      ok({ ...team, pricing: { ...pricing, pricing_groups: [] } })
    )
  await openTeam()
  fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No active billing groups')).toBeVisible()
  expect(screen.getByLabelText('Team Discount Ratio')).toBeEnabled()
  setAuthQueryData(client, key, {
    ...team,
    site_id: 9,
    pricing: {
      ...pricing,
      site_id: 9,
      site_status: 'closing',
      default_pay_ratio: '1',
    },
  })
  expect(
    await screen.findByText(
      'Prices cannot be changed while the site is closing'
    )
  ).toBeVisible()
  expect(
    screen
      .getAllByRole('spinbutton')
      .every((input) => input.hasAttribute('disabled'))
  ).toBe(true)
  expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
})

it('keeps untouched overrides when the first edit is a different group', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(ok(team))
  const put = vi.spyOn(api, 'put').mockResolvedValue(
    ok({
      ...pricing,
      version: 4,
      group_pay_ratios: { ...pricing.group_pay_ratios, local: '0.6' },
    })
  )
  await openTeam()
  fireEvent.change(await screen.findByLabelText('local'), {
    target: { value: '0.6' },
  })
  expect(screen.getByLabelText('Fast')).toHaveValue(0.7)
  await confirmSave()
  expect(put.mock.calls[0][1]).toEqual({
    default_pay_ratio: '0.8',
    group_pay_ratios: { local: '0.6' },
    expected_version: 3,
  })
})

it('restores each team draft when switching A to B and back before saving', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) =>
    ok(
      url.includes('/2')
        ? { ...team, id: 2, name: 'Beta', pricing: { ...pricing, team_id: 2 } }
        : team
    )
  )
  const { switchTo } = await openTeam()
  fireEvent.change(await screen.findByLabelText('Fast'), {
    target: { value: '0.55' },
  })
  switchTo(2)
  await screen.findByText('Beta #2')
  fireEvent.change(screen.getByLabelText('Team Discount Ratio'), {
    target: { value: '0.4' },
  })
  switchTo(1)
  await screen.findByText('Alpha #1')
  expect(screen.getByLabelText('Fast')).toHaveValue(0.55)
  expect(screen.getByLabelText('Team Discount Ratio')).toHaveValue(0.8)
  switchTo(2)
  await screen.findByText('Beta #2')
  expect(screen.getByLabelText('Team Discount Ratio')).toHaveValue(0.4)
  expect(screen.getByLabelText('Fast')).toHaveValue(0.7)
})

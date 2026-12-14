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
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it, onTestFinished, vi } from 'vitest'

import { setAuthQueryData } from '@/hooks/use-auth-query'
import { api } from '@/lib/api'

import { GroupPricingSection } from '../billing/group-pricing-section'
import { SettingsPageProvider } from '../components/settings-page-context'
import { OptionVerificationContext } from '../hooks/option-verification-context'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

async function openEditor() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const actions = document.createElement('div')
  document.body.append(actions)
  onTestFinished(() => {
    client.clear()
    actions.remove()
  })
  const i18n = createInstance()
  await i18n.init({ lng: 'cimode' })
  vi.stubGlobal('matchMedia', () =>
    Object.assign(new EventTarget(), { matches: false })
  )
  const groupDefaults = {
    GroupRatio: '{"vip":1}',
    UserUsableGroups: '{"vip":"VIP"}',
    GroupRatioVersion: 'v1',
  }
  setAuthQueryData(client, ['system-options'], {
    success: true,
    data: Object.entries(groupDefaults).map(([key, value]) => ({ key, value })),
  })
  const prices = [['pricing'], ['pricing', 'vip']].map((key) => [
    ...key,
    { authUserId: null },
  ])
  for (const key of prices) {
    client.setQueryData(key, { group_ratio: { vip: 1 } })
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/adty/admin/groups'
          ? [{ id: 'vip', names: { en: 'VIP' }, descs: {} }]
          : [
              { key: 'GroupRatio', value: '{"vip":3}' },
              { key: 'GroupRatioVersion', value: 'v3' },
              {
                key: 'UserUsableGroups',
                value: groupDefaults.UserUsableGroups,
              },
            ],
    },
  }))
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, version: 'v2' } })
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <OptionVerificationContext.Provider
          value={{
            requestOptionVerification: async () => ({
              proof_token: 'test',
              method: 'password',
              scope: 'option.security.update',
              expires_at: 100,
            }),
          }}
        >
          <SettingsPageProvider actionsContainer={actions}>
            <GroupPricingSection />
          </SettingsPageProvider>
        </OptionVerificationContext.Provider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  const input = await screen.findByRole('spinbutton', { name: 'Ratio' })
  const edit = (value: string) => fireEvent.change(input, { target: { value } })
  const save = () => screen.getByRole('button', { name: 'Save group settings' })
  return { edit, save, input, put, prices, client }
}

it('rejects an empty or negative draft and confirms an intentional change to free pricing', async () => {
  const { edit, save, input, put } = await openEditor()
  for (const value of ['', '-1']) {
    edit(value)
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(save()).toBeDisabled()
  }
  edit('0')
  fireEvent.click(save())
  await screen.findByRole('alertdialog')
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(put).not.toHaveBeenCalled()
  fireEvent.click(save())
  fireEvent.click(await screen.findByRole('button', { name: 'Set to free' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(
    JSON.parse(String((put.mock.calls[0][1] as { value: string }).value))
  ).toEqual({ vip: 0 })
})

it('submits the original version and drops all cached pricing views after success', async () => {
  const { edit, save, put, prices, client } = await openEditor()
  edit('1.5')
  fireEvent.click(save())
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toMatchObject({
    key: 'GroupRatio',
    expected_version: 'v1',
  })
  for (const key of prices) expect(client.getQueryData(key)).toBeUndefined()
  await waitFor(() => expect(save()).toBeEnabled())
  edit('2')
  fireEvent.click(save())
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(put.mock.calls[1][1]).toMatchObject({ expected_version: 'v2' })
})

it('keeps a conflicting draft until the operator reloads the latest prices', async () => {
  const { edit, save, put, input } = await openEditor()
  put.mockRejectedValueOnce({
    response: { status: 409, data: { success: false } },
  })
  edit('1.5')
  fireEvent.click(save())
  const reload = await screen.findByRole('button', { name: 'Reload pricing' })
  expect(input).toHaveValue(1.5)
  expect(save()).toBeDisabled()
  fireEvent.click(reload)
  await waitFor(() => expect(input).toHaveValue(3))
  edit('4')
  fireEvent.click(save())
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(put.mock.calls[1][1]).toMatchObject({ expected_version: 'v3' })
})

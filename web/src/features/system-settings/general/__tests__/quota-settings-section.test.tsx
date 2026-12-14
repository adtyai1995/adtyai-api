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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { OptionVerificationContext } from '../../hooks/option-verification-context'
import { QuotaSettingsSection } from '../quota-settings-section'

const i18n = createInstance()
let client: QueryClient
let actions: HTMLDivElement

beforeEach(async () => {
  await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
  vi.stubGlobal('scrollTo', vi.fn())
  client = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
  actions = document.createElement('div')
  document.body.append(actions)
})

afterEach(() => {
  cleanup()
  actions.remove()
  client.clear()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function renderQuotaSettings(freePreConsume = true) {
  const requestVerification = vi.fn(async () => ({
    proof_token: 'quota-settings-proof',
    expires_at: 9_999_999_999,
    method: '2fa' as const,
    scope: 'option.security.update' as const,
  }))
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } } as never)
  const rootRoute = createRootRoute({
    component: () => (
      <OptionVerificationContext.Provider
        value={{ requestOptionVerification: requestVerification }}
      >
        <SettingsPageProvider actionsContainer={actions}>
          <QuotaSettingsSection
            defaultValues={{
              QuotaForNewUser: 0,
              quota_setting: {
                enable_free_model_pre_consume: freePreConsume,
                pre_consume_multiplier: 1.5,
              },
            }}
          />
        </SettingsPageProvider>
      </OptionVerificationContext.Provider>
    ),
  })
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  return { put, requestVerification }
}

it('blocks the entire save before option verification when the multiplier is below one', async () => {
  const { put, requestVerification } = renderQuotaSettings()
  const multiplier = await screen.findByLabelText(
    'Input pre-consume multiplier'
  )
  fireEvent.change(screen.getByLabelText('New User Quota'), {
    target: { value: '100' },
  })
  fireEvent.change(multiplier, { target: { value: '0.5' } })

  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  })

  expect(multiplier.getAttribute('aria-invalid')).toBe('true')
  expect(requestVerification).not.toHaveBeenCalled()
  expect(put).not.toHaveBeenCalled()
})

it.each([1, 2.25])(
  'saves a supported pre-consume multiplier of %s',
  async (value) => {
    const { put } = renderQuotaSettings()
    const multiplier = await screen.findByLabelText(
      'Input pre-consume multiplier'
    )
    fireEvent.change(multiplier, { target: { value: String(value) } })
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => {
      expect(put).toHaveBeenCalledWith(
        '/api/option/',
        { key: 'quota_setting.pre_consume_multiplier', value },
        {
          headers: { 'X-Security-Proof': 'quota-settings-proof' },
          singleUseAuthorization: true,
        }
      )
    })
  }
)

it('keeps free model pre-consume enabled when saved values contain the old disabled flag', async () => {
  const { put, requestVerification } = renderQuotaSettings(false)
  const freePreConsume = await screen.findByRole('switch')

  expect(freePreConsume.getAttribute('aria-checked')).toBe('true')
  fireEvent.click(freePreConsume)
  expect(freePreConsume.getAttribute('aria-checked')).toBe('true')
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  })

  expect(requestVerification).not.toHaveBeenCalled()
  expect(put).not.toHaveBeenCalled()
})

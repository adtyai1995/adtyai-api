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
import { BotProtectionSection } from '../bot-protection-section'

const i18n = createInstance()
let client: QueryClient
let actions: HTMLDivElement

beforeEach(async () => {
  await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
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
})

function renderBotProtection(savedSiteKey = 'saved-site-key') {
  const requestVerification = vi.fn(async (_key: string) => ({
    proof_token: 'turnstile-proof',
    expires_at: 9_999_999_999,
    method: '2fa' as const,
    scope: 'option.security.update' as const,
  }))
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } } as never)

  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <OptionVerificationContext.Provider
          value={{ requestOptionVerification: requestVerification }}
        >
          <SettingsPageProvider actionsContainer={actions}>
            <BotProtectionSection
              defaultValues={{
                TurnstileCheckEnabled: false,
                TurnstileSiteKey: savedSiteKey,
                TurnstileSecretKey: '',
              }}
              secretConfigured
            />
          </SettingsPageProvider>
        </OptionVerificationContext.Provider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  return { put, requestVerification }
}

it('saves the trimmed site key before enabling Turnstile and keeps the stored secret unchanged', async () => {
  const { put, requestVerification } = renderBotProtection()
  const siteKey = screen.getByRole('textbox', { name: 'Site Key' })
  fireEvent.change(siteKey, { target: { value: '  replacement-site-key  ' } })
  fireEvent.click(screen.getByRole('switch', { name: 'Enable Turnstile' }))

  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  })

  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(put.mock.calls.map((call) => call[1])).toEqual([
    { key: 'TurnstileSiteKey', value: 'replacement-site-key' },
    { key: 'TurnstileCheckEnabled', value: true },
  ])
  expect(requestVerification.mock.calls.map((call) => call[0])).toEqual([
    'TurnstileSiteKey',
    'TurnstileCheckEnabled',
  ])
  expect(put.mock.calls[0]?.[2]).toEqual({
    headers: { 'X-Security-Proof': 'turnstile-proof' },
    singleUseAuthorization: true,
  })
  await waitFor(() => {
    expect((siteKey as HTMLInputElement).value).toBe('replacement-site-key')
  })

  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  })
  expect(put).toHaveBeenCalledTimes(2)
})

it('does not save or ask for verification when only surrounding site-key whitespace changes', async () => {
  const { put, requestVerification } = renderBotProtection()
  const siteKey = screen.getByRole('textbox', { name: 'Site Key' })
  fireEvent.change(siteKey, { target: { value: '  saved-site-key  ' } })

  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  })

  expect(put).not.toHaveBeenCalled()
  expect(requestVerification).not.toHaveBeenCalled()
  expect((siteKey as HTMLInputElement).value).toBe('saved-site-key')
})

it('saves the normalized site key when the stored value contains surrounding whitespace', async () => {
  const { put, requestVerification } = renderBotProtection('  saved-site-key  ')
  const siteKey = screen.getByRole('textbox', { name: 'Site Key' })
  expect((siteKey as HTMLInputElement).value).toBe('saved-site-key')

  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  })

  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0]?.[1]).toEqual({
    key: 'TurnstileSiteKey',
    value: 'saved-site-key',
  })
  expect(requestVerification.mock.calls.map((call) => call[0])).toEqual([
    'TurnstileSiteKey',
  ])

  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  })
  expect(put).toHaveBeenCalledTimes(1)
})

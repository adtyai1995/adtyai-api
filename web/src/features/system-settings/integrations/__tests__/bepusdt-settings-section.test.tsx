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
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { OptionVerificationContext } from '../../hooks/option-verification-context'
import { BEpusdtSettingsSection } from '../bepusdt-settings-section'

const i18n = createInstance()
let client: QueryClient

beforeEach(async () => {
  await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
  client = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
})

function renderGatewaySettings(enabled: boolean, baseUrl = '') {
  const requestVerification = vi.fn(async () => ({
    proof_token: 'bepusdt-settings-proof',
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
          <BEpusdtSettingsSection
            defaultValues={{
              enabled,
              baseUrl,
              tradeTypes: '["usdt.trc20"]',
              orderMinutes: 10,
              secretConfigured: true,
            }}
            inlineActions
          />
        </OptionVerificationContext.Provider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  return { put, requestVerification }
}

it.each([
  { enabled: true, address: 'http://localhost:8080' },
  { enabled: false, address: 'https://10.0.0.5' },
  { enabled: true, address: 'https://169.254.169.254' },
  { enabled: true, address: 'https://[::1]' },
  { enabled: true, address: 'https://[::ffff:10.0.0.5]' },
  { enabled: true, address: 'https://[fc00::1]' },
  { enabled: false, address: 'https://100.64.0.1' },
  { enabled: true, address: 'https://metadata.google.internal' },
  { enabled: true, address: 'https://user@gateway.example.com' },
  { enabled: true, address: 'https://gateway.example.com?' },
  { enabled: true, address: 'https://gateway.example.com#' },
  { enabled: true, address: 'https://gateway.example.com:0' },
])(
  'rejects $address before verification with payments enabled=$enabled',
  ({ enabled, address }) => {
    const { put, requestVerification } = renderGatewaySettings(enabled)
    const gateway = screen.getByLabelText('Gateway address')
    fireEvent.change(gateway, { target: { value: address } })
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

    expect(gateway.getAttribute('aria-invalid')).toBe('true')
    expect(requestVerification).not.toHaveBeenCalled()
    expect(put).not.toHaveBeenCalled()
  }
)

it.each([
  {
    scenario: 'trims and saves a valid HTTPS address with a path',
    enabled: true,
    saved: 'https://old.example.com',
    input: ' https://gateway.example.com:8443/pay ',
    expected: 'https://gateway.example.com:8443/pay',
  },
  {
    scenario: 'allows clearing the address while payments are disabled',
    enabled: false,
    saved: 'https://gateway.example.com',
    input: '',
    expected: '',
  },
  {
    scenario: 'saves a public IPv6 address',
    enabled: false,
    saved: '',
    input: 'https://[2606:4700:4700::1111]',
    expected: 'https://[2606:4700:4700::1111]',
  },
])('$scenario', async ({ enabled, saved, input, expected }) => {
  const { put } = renderGatewaySettings(enabled, saved)
  const gateway = screen.getByLabelText('Gateway address')
  fireEvent.change(gateway, { target: { value: input } })
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

  expect(gateway.getAttribute('aria-invalid')).toBe('false')
  await waitFor(() => {
    expect(put).toHaveBeenCalledWith(
      '/api/option/',
      { key: 'adty_bepusdt.base_url', value: expected },
      {
        headers: { 'X-Security-Proof': 'bepusdt-settings-proof' },
        singleUseAuthorization: true,
      }
    )
  })
})

it('allows saving disabled USDT settings with zero chains selected', async () => {
  const requestVerification = vi.fn(async () => ({
    proof_token: 'bepusdt-settings-proof',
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
          <BEpusdtSettingsSection
            defaultValues={{
              enabled: false,
              baseUrl: 'https://gateway.example.com',
              tradeTypes: '[]',
              orderMinutes: 10,
              secretConfigured: true,
            }}
            inlineActions
          />
        </OptionVerificationContext.Provider>
      </QueryClientProvider>
    </I18nextProvider>
  )

  expect(screen.queryByText('Choose at least one chain')).toBeNull()
  const gateway = screen.getByLabelText('Gateway address')
  fireEvent.change(gateway, { target: { value: '' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => {
    expect(put).toHaveBeenCalledWith(
      '/api/option/',
      { key: 'adty_bepusdt.base_url', value: '' },
      {
        headers: { 'X-Security-Proof': 'bepusdt-settings-proof' },
        singleUseAuthorization: true,
      }
    )
  })
})

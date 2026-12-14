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
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { OptionVerificationContext } from '../../hooks/option-verification-context'
import { PricingSection } from '../pricing-section'

describe('USD-only pricing settings', () => {
  const i18n = createInstance()
  let client: QueryClient
  let actions: HTMLDivElement

  beforeEach(async () => {
    await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
    vi.stubGlobal('scrollTo', vi.fn())
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }))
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

  function renderPricingSettings() {
    const rootRoute = createRootRoute({
      component: () => (
        <OptionVerificationContext.Provider
          value={{
            requestOptionVerification: async () => ({
              proof_token: 'pricing-exchange-rate-proof',
              expires_at: 9999999999,
              method: '2fa',
              scope: 'option.security.update',
            }),
          }}
        >
          <SettingsPageProvider actionsContainer={actions}>
            <PricingSection
              defaultValues={{
                USDExchangeRate: 7,
                DisplayInCurrencyEnabled: false,
                DisplayTokenStatEnabled: false,
                general_setting: { quota_display_type: 'CNY' },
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
    return render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <RouterProvider router={router} />
        </QueryClientProvider>
      </I18nextProvider>
    )
  }

  it('displays fixed USD without a CNY selector when legacy settings contain CNY', async () => {
    renderPricingSettings()

    await screen.findByText('Pricing & Display')
    expect(screen.queryByRole('combobox', { name: 'Display Mode' })).toBeNull()
    expect(screen.getByDisplayValue('USD')).toBeTruthy()
    expect(
      screen
        .getByRole('textbox', { name: 'Display Mode' })
        .hasAttribute('readonly')
    ).toBe(true)
    expect(
      screen.queryByRole('switch', { name: 'Display in Currency' })
    ).toBeNull()
    expect(
      screen.getByRole('spinbutton', { name: 'USD Exchange Rate' })
    ).toBeTruthy()
  })

  it('saves a changed payment exchange rate without changing currency or quota protocols', async () => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } } as never)
    renderPricingSettings()

    const rate = await screen.findByLabelText(
      /^(USD Exchange Rate|CNY per USD)$/
    )
    fireEvent.change(rate, { target: { value: '7.25' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => {
      expect(put).toHaveBeenCalledWith(
        '/api/option/',
        { key: 'USDExchangeRate', value: '7.25' },
        {
          headers: { 'X-Security-Proof': 'pricing-exchange-rate-proof' },
          singleUseAuthorization: true,
        }
      )
    })
    expect(put).toHaveBeenCalledTimes(1)
  })
})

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
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it } from 'vitest'

import zhConsole from '@/i18n/locales/zh-console.json'

import { GeminiSettingsCard } from '../gemini-settings-card'

afterEach(cleanup)

it.each([
  ['["gemini", 123]', 'Expected a JSON array of model identifiers'],
  ['[', 'Invalid JSON'],
])(
  'localizes the Imagine model validation error for %s',
  async (input, key) => {
    const i18n = createInstance()
    await i18n.init({ lng: 'zh', resources: { zh: zhConsole } })
    render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={new QueryClient()}>
          <GeminiSettingsCard
            defaultValues={{
              gemini: {
                safety_settings: '{}',
                version_settings: '{}',
                supported_imagine_models: input,
                thinking_adapter_enabled: false,
                thinking_adapter_budget_tokens_percentage: 0.5,
                function_call_thought_signature_enabled: true,
                remove_function_response_id_enabled: true,
              },
            }}
          />
        </QueryClientProvider>
      </I18nextProvider>
    )

    const field = screen.getByLabelText(i18n.t('Supported Imagine Models'))
    const form = field.closest('form')
    if (!form) throw new Error('Missing Gemini settings form')
    fireEvent.submit(form)
    expect(i18n.t(key)).not.toBe(key)
    expect(await screen.findByText(i18n.t(key), { selector: 'p' })).toBeTruthy()
  }
)

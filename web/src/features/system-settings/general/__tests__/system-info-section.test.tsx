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
import { cleanup, render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { SystemInfoSection } from '../system-info-section'

const i18n = createInstance()
let client: QueryClient
let actions: HTMLDivElement

beforeEach(async () => {
  await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
  vi.stubGlobal('scrollTo', vi.fn())
  client = new QueryClient()
  actions = document.createElement('div')
  document.body.append(actions)
})

afterEach(() => {
  cleanup()
  actions.remove()
  client.clear()
  vi.unstubAllGlobals()
})

it('explains the dedicated API host and blank-value fallback beside the task public address', async () => {
  const rootRoute = createRootRoute({
    component: () => (
      <SettingsPageProvider actionsContainer={actions}>
        <SystemInfoSection
          defaultValues={{
            SystemName: 'ADTY AI',
            ServerAddress: 'https://console.example.com',
            TaskPublicAddress: '',
            Logo: '',
            Footer: '',
            general_setting: { docs_link: '' },
          }}
        />
      </SettingsPageProvider>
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

  const address = await screen.findByRole('textbox', {
    name: 'Async Task Public Address',
  })
  const description = document.querySelector(
    `[id="${address.getAttribute('aria-describedby') ?? ''}"]`
  )
  expect(description?.textContent).toContain(
    "Use the same host as the main site's dedicated API domain."
  )
  expect(description?.textContent).toContain(
    "Leave blank to use the main site's dedicated API base URL."
  )
  expect(address.getAttribute('placeholder')).toBe(
    'https://api.example.com/tasks'
  )
})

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
import {
  onlineManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import { act, cleanup, fireEvent, render } from '@testing-library/react'
import type { AxiosAdapter } from 'axios'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { adtySiteQueryKey } from '@/lib/adty-site'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { SiteChat } from '../site-chat'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

const site = {
  site_id: 0,
  chat_provider: 'salesmartly',
  chat_origin: 'https://chat.example.net',
  salesmartly_project: 'project_12_34_56',
  support_contact: 'contact@example.org',
  telegram_url: 'https://t.me/example',
  tawk_property_id: 'p',
  tawk_widget_id: 'w',
}
const originalAdapter = api.defaults.adapter
const request = vi.fn<AxiosAdapter>()
const unavailable = { response: { status: 503 } }
let client: QueryClient

function serve(config = site) {
  request.mockImplementation(async (options) => ({
    config: options,
    status: 200,
    statusText: 'OK',
    headers: {},
    data: { success: true, data: config },
  }))
}

function page() {
  const router = createRouter({
    routeTree: createRootRoute(),
    history: createMemoryHistory(),
  })
  return render(
    <QueryClientProvider client={client}>
      <RouterContextProvider router={router}>
        <SiteChat pathname='/sign-in'>{null}</SiteChat>
      </RouterContextProvider>
    </QueryClientProvider>
  )
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms)
  })
}

beforeEach(() => {
  vi.useFakeTimers()
  client = new QueryClient()
  api.defaults.adapter = request
})

afterEach(() => {
  cleanup()
  client.clear()
  onlineManager.setOnline(true)
  useAuthStore.getState().auth.reset()
  api.defaults.adapter = originalAdapter
  request.mockReset()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

it('rechecks an initial 503 on the same page and stops polling the recovered idle launcher', async () => {
  request.mockRejectedValue(unavailable)
  const view = page()
  await advance(2)
  await advance(15_001)
  expect(view.queryByRole('button')).toBeNull()
  serve()
  await advance(15_001)
  expect(view.getByRole('button', { name: 'Live chat' })).toBeTruthy()
  expect(view.container.querySelector('iframe')).toBeNull()
  request.mockClear()
  await advance(610_000)
  expect(request).not.toHaveBeenCalled()
})

async function openAfterIdleFailure() {
  client.setQueryData(adtySiteQueryKey, site)
  request.mockRejectedValue(unavailable)
  const view = page()
  await advance(310_000)
  expect(request).not.toHaveBeenCalled()
  fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  await advance(2)
  return view
}

it('keeps only retry and ticket options when opening after five idle minutes fails', async () => {
  const view = await openAfterIdleFailure()
  expect(view.getByRole('alert')).toBeTruthy()
  expect(view.queryByRole('button', { name: 'Live chat' })).toBeNull()
  expect(view.container.querySelector('iframe')).toBeNull()
  expect(view.queryByText(site.support_contact)).toBeNull()
  expect(view.queryByRole('link', { name: 'Contact on Telegram' })).toBeNull()
  expect(
    view
      .getByRole('link', { name: 'Sign in to submit a ticket' })
      .getAttribute('href')
  ).toBe('/support#new-ticket')

  serve()
  fireEvent.click(view.getByRole('button', { name: 'Try again' }))
  await advance(2)
  expect(view.container.querySelector('iframe')?.getAttribute('src')).toBe(
    site.chat_origin
  )
})

it('recovers after a failed idle click without reopening the old project', async () => {
  const view = await openAfterIdleFailure()
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
  expect(view.queryByRole('button')).toBeNull()
  serve({ ...site, salesmartly_project: 'project_4_5_6' })
  await advance(15_001)
  expect(
    view
      .getByRole('button', { name: 'Live chat' })
      .getAttribute('aria-expanded')
  ).toBe('false')
  expect(view.container.querySelector('iframe')).toBeNull()
})

it('keeps expired settings retired while a paused opening request reconnects', async () => {
  client.setQueryData(adtySiteQueryKey, site)
  const view = page()
  await advance(310_000)
  onlineManager.setOnline(false)
  fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  await advance(2)
  expect(view.getByRole('alert')).toBeTruthy()
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  request.mockImplementationOnce(async () => {
    await pending
    throw unavailable
  })
  onlineManager.setOnline(true)
  try {
    await advance(2)
    expect(request).toHaveBeenCalledOnce()
    expect(view.queryByRole('button', { name: 'Live chat' })).toBeNull()
    expect(view.queryByText(site.support_contact)).toBeNull()
  } finally {
    release()
    await advance(2)
  }
})

it.each([403, 404])(
  'stops recovery immediately when a user retry confirms HTTP %i',
  async (status) => {
    const view = await openAfterIdleFailure()
    request.mockRejectedValue({ response: { status } })
    fireEvent.click(view.getByRole('button', { name: 'Try again' }))
    await advance(2)
    expect(view.queryByRole('dialog')).toBeNull()
    request.mockClear()
    serve()
    await advance(30_000)
    expect(request).not.toHaveBeenCalled()
    expect(view.container.querySelector('a,button,iframe')).toBeNull()
  }
)

it.each(['salesmartly', 'tawk'])(
  'rechecks expired %s on the same page and restores only the newly confirmed customer launcher',
  async (provider) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 8, role: 1, username: 'customer' })
    const config = { ...site, chat_provider: provider }
    client.setQueryData(adtySiteQueryKey, config)
    serve(config)
    const view = page()
    if (provider === 'salesmartly') {
      fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
      await advance(2)
      const frame = view.container.querySelector('iframe')
      if (!frame?.contentWindow) throw new Error('Missing customer frame')
      vi.spyOn(frame.contentWindow, 'postMessage').mockImplementation(() => {})
      fireEvent.load(frame)
      fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
    } else {
      expect(view.getByRole('link', { name: 'Support' })).toBeTruthy()
    }
    request.mockRejectedValue(unavailable)
    await advance(299_000)
    expect(
      view.container.querySelector(provider === 'tawk' ? 'a' : 'iframe')
    ).toBeTruthy()
    await advance(21_000)
    expect(view.container.querySelector('a,button,iframe')).toBeNull()

    serve({ ...site, chat_origin: 'https://new.example.net' })
    await advance(15_001)
    expect(view.container.querySelector('iframe')).toBeNull()
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
    await advance(2)
    expect(view.container.querySelector('iframe')?.getAttribute('src')).toBe(
      'https://new.example.net'
    )
    expect(view.getByRole('link', { name: 'Submit ticket' })).toBeTruthy()
  }
)

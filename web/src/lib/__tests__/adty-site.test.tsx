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
  focusManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import {
  createRootRoute,
  createMemoryHistory,
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  waitFor,
  within,
} from '@testing-library/react'
import type { AxiosAdapter, InternalAxiosRequestConfig } from 'axios'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { adtySiteQueryKey, useAdtySite, useApiBaseUrl } from '@/lib/adty-site'
import { api } from '@/lib/api'
import { SiteChat } from '@/lib/chat/site-chat'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}))

const site = {
  site_id: 12,
  support_contact: 'site@example.org',
  chat_provider: 'salesmartly',
  chat_origin: 'https://chat.example.net',
  salesmartly_project: 'project_12_34_56',
}
const originalAdapter = api.defaults.adapter
let client: QueryClient

beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, refetchOnWindowFocus: false } },
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  delete document.documentElement.dataset.adtySiteId
  delete document.documentElement.dataset.siteApi
  api.defaults.adapter = originalAdapter
  focusManager.setFocused(undefined)
  vi.useRealTimers()
})

it('bounds site-setting requests and disables automatic retries', async () => {
  const retryClient = new QueryClient({
    defaultOptions: { queries: { retry: 3, retryDelay: 0 } },
  })
  let request: InternalAxiosRequestConfig | undefined
  const adapter = vi.fn<AxiosAdapter>(async (config) => {
    request = config
    throw new Error('offline')
  })
  api.defaults.adapter = adapter
  const { result, unmount } = renderHook(() => useAdtySite(), {
    wrapper: ({ children }) => (
      <QueryClientProvider client={retryClient}>{children}</QueryClientProvider>
    ),
  })

  await waitFor(() => expect(result.current.isError).toBe(true))
  expect(adapter).toHaveBeenCalledOnce()
  expect(request?.timeout).toBe(10_000)
  expect(request?.timeout).toBeLessThan(15_000)
  unmount()
  retryClient.clear()
})

it('does not borrow the old API address from status or HTML after removal or reassignment', async () => {
  const old = 'https://old-api.example.org'
  document.documentElement.dataset.adtySiteId = String(site.site_id)
  document.documentElement.dataset.siteApi = old
  client.setQueryData(STATUS_QUERY_KEY, {
    adty_site: { id: site.site_id },
    api_base_url: old,
  })
  client.setQueryData(adtySiteQueryKey, site)
  const { result } = renderHook(() => useApiBaseUrl(), {
    wrapper: ({ children }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  })
  expect(result.current).toBe(old)
  act(() => {
    client.setQueryData(adtySiteQueryKey, { ...site, api_base_url: '' })
  })
  await waitFor(() => expect(result.current).toBe(''))
  act(() => {
    client.setQueryData(adtySiteQueryKey, { ...site, api_base_url: old })
  })
  await waitFor(() => expect(result.current).toBe(old))
  api.defaults.adapter = () => Promise.reject({ response: { status: 404 } })
  await act(() => client.invalidateQueries({ queryKey: adtySiteQueryKey }))
  await waitFor(() => expect(result.current).toBe(''))
  act(() => {
    client.setQueryData(adtySiteQueryKey, {
      site_id: 19,
      api_base_url: 'https://new-api.example.org',
    })
  })
  await waitFor(() =>
    expect(result.current).toBe('https://new-api.example.org')
  )
  act(() => {
    client.setQueryData(adtySiteQueryKey, { site_id: 19, api_base_url: '' })
  })
  await waitFor(() => expect(result.current).toBe(''))
})

function Contact() {
  const query = useAdtySite()
  return <span aria-busy={query.isLoading}>{query.data?.support_contact}</span>
}

const router = createRouter({
  routeTree: createRootRoute(),
  history: createMemoryHistory(),
})
function page() {
  return render(
    <QueryClientProvider client={client}>
      <RouterContextProvider router={router}>
        <SiteChat pathname='/'>
          <Contact />
        </SiteChat>
      </RouterContextProvider>
    </QueryClientProvider>
  )
}

function reply(config: InternalAxiosRequestConfig, data: typeof site) {
  return {
    config,
    data: { success: true, data },
    status: 200,
    statusText: 'OK',
    headers: {},
  }
}

it.each([403, 404])(
  'keeps chat on a transient failure but clears the frame and contact on HTTP %i',
  async (status) => {
    client.setQueryData(adtySiteQueryKey, site)
    const offline: AxiosAdapter = () => Promise.reject(new Error('offline'))
    api.defaults.adapter = async (config) => reply(config, site)
    const view = page()
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
    const frame = await within(view.getByRole('dialog')).findByTitle(
      'Live chat'
    )
    api.defaults.adapter = offline
    const refresh = () =>
      act(() => client.invalidateQueries({ queryKey: adtySiteQueryKey }))
    await refresh()
    expect(view.container.querySelector('iframe')).toBe(frame)
    expect(view.getByText(site.support_contact)).toBeTruthy()
    api.defaults.adapter = () => Promise.reject({ response: { status } })
    await refresh()
    await waitFor(() => expect(frame.isConnected).toBe(false))
    expect(view.queryByText(site.support_contact)).toBeNull()
    expect(view.queryByRole('button')).toBeNull()
    api.defaults.adapter = offline
    await refresh()
    expect(client.getQueryData(adtySiteQueryKey)).toBeNull()
    expect(view.queryByRole('button')).toBeNull()
  }
)

it('cancels even a pending initial GET on save and ignores its late response', async () => {
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  const requests: InternalAxiosRequestConfig[] = []
  api.defaults.adapter = async (config) => {
    requests.push(config)
    if (requests.length === 1) {
      await pending
      return reply(config, site)
    }
    return reply(config, {
      ...site,
      chat_provider: 'off',
      support_contact: 'new@example.org',
    })
  }
  const view = page()
  await waitFor(() => expect(requests).toHaveLength(1))
  const saved = client.invalidateQueries({ queryKey: adtySiteQueryKey })
  try {
    expect(requests[0].signal?.aborted).toBe(true)
    expect(view.container.querySelector('[aria-busy=true]')).toBeTruthy()
    expect(await view.findByText('new@example.org')).toBeTruthy()
  } finally {
    release()
    await saved
  }
  expect(requests.map((request) => request.url)).toEqual([
    '/api/adty/site',
    '/api/adty/site',
  ])
  expect(view.queryByRole('button')).toBeNull()
})

it('rechecks stale public settings once on return to the tab', async () => {
  vi.useFakeTimers({ toFake: ['Date'] })
  client.setQueryData(adtySiteQueryKey, site)
  const adapter = vi.fn<AxiosAdapter>(async (config) =>
    reply(config, { ...site, chat_provider: 'off' })
  )
  api.defaults.adapter = adapter
  const view = page()
  expect(view.getByRole('button')).toBeTruthy()
  focusManager.setFocused(false)
  vi.setSystemTime(Date.now() + 6 * 60_000)
  focusManager.setFocused(true)
  await waitFor(() => expect(view.queryByRole('button')).toBeNull())
  expect(adapter).toHaveBeenCalledOnce()
})

it('rechecks a retained conversation on reopen and removes it when another node disables chat', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  client.setQueryData(adtySiteQueryKey, site)
  let enabled = true
  const adapter = vi.fn<AxiosAdapter>(async (config) =>
    reply(config, enabled ? site : { ...site, chat_provider: 'off' })
  )
  api.defaults.adapter = adapter
  const view = page()
  act(() => vi.advanceTimersByTime(600_000))
  expect(adapter).not.toHaveBeenCalled()
  const toggle = () =>
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  toggle()
  const frame = await within(
    view.getByRole('dialog')
  ).findByTitle<HTMLIFrameElement>('Live chat')
  if (!frame.contentWindow) throw new Error('Missing frame window')
  vi.spyOn(frame.contentWindow, 'postMessage').mockImplementation(() => {})
  fireEvent.load(frame)
  await vi.waitFor(() => expect(adapter).toHaveBeenCalledTimes(1))
  toggle()
  toggle()
  await vi.waitFor(() => expect(adapter).toHaveBeenCalledTimes(2))
  toggle()
  enabled = false
  act(() => vi.advanceTimersByTime(15_000))
  await vi.waitFor(() => expect(frame.isConnected).toBe(false))
  expect(view.queryByRole('button')).toBeNull()
  act(() => vi.advanceTimersByTime(60_000))
  expect(adapter).toHaveBeenCalledTimes(3)
})

it.each(['off', 'another site', 'another project', 'another origin'])(
  'does not contact the cached project before the site answers: %s',
  async (change) => {
    client.setQueryData(adtySiteQueryKey, site)
    let release!: () => void
    const pending = new Promise<void>((resolve) => {
      release = resolve
    })
    api.defaults.adapter = async (config) => {
      await pending
      const latest = { ...site }
      if (change === 'off') latest.chat_provider = 'off'
      if (change === 'another site') latest.site_id++
      if (change === 'another project') {
        latest.salesmartly_project = 'project_4_5_6'
      }
      if (change === 'another origin') {
        latest.chat_origin = 'https://other.example.net'
      }
      return reply(config, latest)
    }
    const view = page()
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
    try {
      expect(view.getByRole('status')).toBeTruthy()
      expect(view.container.querySelector('iframe')).toBeNull()
    } finally {
      release()
    }
    await waitFor(() => expect(view.queryByRole('dialog')).toBeNull())
    expect(view.container.querySelector('iframe')).toBeNull()
  }
)

it('keeps contact and retry available without starting a stale project when the opening check fails', async () => {
  client.setQueryData(adtySiteQueryKey, site)
  api.defaults.adapter = () => Promise.reject(new Error('offline'))
  const view = page()
  fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  expect(await view.findByRole('alert')).toBeTruthy()
  expect(view.container.querySelector('iframe')).toBeNull()
  api.defaults.adapter = async (config) => reply(config, site)
  fireEvent.click(view.getByRole('button', { name: 'Try again' }))
  expect(
    await within(view.getByRole('dialog')).findByTitle('Live chat')
  ).toBeTruthy()
})

it('removes a direct Tawk link after shutdown without navigation or an embedded script', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  client.setQueryData(adtySiteQueryKey, {
    ...site,
    chat_provider: 'tawk',
    tawk_property_id: 'p',
    tawk_widget_id: 'w',
  })
  api.defaults.adapter = async (config) =>
    reply(config, { ...site, chat_provider: 'off' })
  const view = render(
    <QueryClientProvider client={client}>
      <SiteChat pathname='/sign-in'>{null}</SiteChat>
    </QueryClientProvider>
  )
  expect(view.getByRole('link')).toBeTruthy()
  act(() => vi.advanceTimersByTime(15_000))
  await vi.waitFor(() => expect(view.queryByRole('link')).toBeNull())
  expect(document.querySelector('#adty-tawk-script')).toBeNull()
})

it('replaces a stalled site check on retry and ignores a late shutdown from the cancelled GET', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  client.setQueryData(adtySiteQueryKey, site)
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  let previous: InternalAxiosRequestConfig | undefined
  api.defaults.adapter = async (config) => {
    if (!previous) {
      previous = config
      await pending
      return reply(config, { ...site, chat_provider: 'off' })
    }
    return reply(config, site)
  }
  const view = page()
  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  })
  act(() => vi.advanceTimersByTime(15_000))
  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Try again' }))
  })
  try {
    expect(previous?.signal?.aborted).toBe(true)
    expect(view.container.querySelector('iframe')).toBeTruthy()
  } finally {
    await act(async () => release())
  }
  expect(client.getQueryData(adtySiteQueryKey)).toEqual(site)
})

it('does not renew an unused SaleSmartly project in the background', async () => {
  vi.useFakeTimers()
  client.setQueryData(adtySiteQueryKey, site)
  const adapter = vi.fn<AxiosAdapter>(async (request) => reply(request, site))
  api.defaults.adapter = adapter
  const view = page()
  await act(async () => {
    await vi.advanceTimersByTimeAsync(610_000)
  })
  expect(adapter).not.toHaveBeenCalled()
  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
    await vi.advanceTimersByTimeAsync(2)
  })
  expect(adapter).toHaveBeenCalledOnce()
  expect(view.container.querySelector('iframe')).toBeTruthy()
})

it.each(['salesmartly', 'tawk'])(
  'expires %s five minutes after the last good settings even on repeated failures, then recovers',
  async (provider) => {
    vi.useFakeTimers({
      toFake: [
        'Date',
        'setInterval',
        'clearInterval',
        'setTimeout',
        'clearTimeout',
      ],
    })
    const config = {
      ...site,
      chat_provider: provider,
      tawk_property_id: 'p',
      tawk_widget_id: 'w',
    }
    client.setQueryData(adtySiteQueryKey, config)
    const adapter = vi.fn<AxiosAdapter>(async (request) =>
      reply(request, config)
    )
    api.defaults.adapter = adapter
    const view = render(
      <QueryClientProvider client={client}>
        <RouterContextProvider router={router}>
          <SiteChat pathname='/sign-in'>{null}</SiteChat>
        </RouterContextProvider>
      </QueryClientProvider>
    )
    if (provider === 'salesmartly') {
      await act(async () => {
        fireEvent.click(view.getByRole('button'))
        await vi.advanceTimersByTimeAsync(1)
      })
      expect(view.container.querySelector('iframe')).toBeTruthy()
    }
    adapter.mockRejectedValue(new Error('offline'))
    const configQuery = client.getQueryState(adtySiteQueryKey)
    if (!configQuery) throw new Error('Missing public site configuration')
    const remaining = configQuery.dataUpdatedAt + 300_000 - Date.now()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(remaining - 1)
    })
    expect(view.container.querySelector('a,button')).toBeTruthy()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(view.container.querySelector('a,button,iframe')).toBeNull()
    adapter.mockImplementation(async (request) => reply(request, config))
    await act(async () => {
      window.dispatchEvent(new Event('focus'))
      await vi.advanceTimersByTimeAsync(2)
    })
    expect(view.container.querySelector('a,button')).toBeTruthy()
    expect(view.container.querySelector('iframe')).toBeNull()
  }
)

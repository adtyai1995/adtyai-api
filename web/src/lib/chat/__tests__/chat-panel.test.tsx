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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import { act, cleanup, fireEvent, render } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import type { AdtySite } from '@/lib/adty-site'
import { reloadDocument } from '@/lib/reload-document'

import { ChatPanel } from '../chat-panel'
import type { RefreshSite } from '../use-chat-session'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

vi.mock('@/lib/reload-document', () => ({ reloadDocument: vi.fn() }))

const site: AdtySite = {
  api_base_url: '',
  support_email: '',
  support_hours: '',
  telegram_url: 'https://t.me/example',
  chat_provider: 'salesmartly',
  salesmartly_project: 'project_1_2_3',
  chat_origin: 'https://chat.example.net',
  tawk_property_id: '',
  tawk_widget_id: '',
}

const refreshSite = vi.fn<RefreshSite>(async () => ({ data: site }))

const router = createRouter({
  routeTree: createRootRoute(),
  history: createMemoryHistory(),
})
function panel(payment = false, config = site) {
  return (
    <RouterContextProvider router={router}>
      <ChatPanel
        site={config}
        signedIn={false}
        payment={payment}
        refreshSite={refreshSite}
        onSupportPage={false}
      />
    </RouterContextProvider>
  )
}

async function connect() {
  type TestPort = EventTarget & {
    start: ReturnType<typeof vi.fn>
    postMessage: ReturnType<typeof vi.fn>
    close: ReturnType<typeof vi.fn>
  }
  const ports: TestPort[] = []
  const createPort = (): TestPort => {
    const port = Object.assign(new EventTarget(), {
      start: vi.fn(),
      postMessage: vi.fn(),
      close: vi.fn(),
    })
    ports.push(port)
    return port
  }
  vi.stubGlobal(
    'MessageChannel',
    class {
      port1 = createPort()
      port2 = {}
    }
  )
  const view = render(panel())
  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  })
  const frame = view.container.querySelector('iframe')
  if (!frame?.contentWindow) throw new Error('Missing chat frame')
  vi.spyOn(frame.contentWindow, 'postMessage').mockImplementation(() => {})
  fireEvent.load(frame)
  const port = ports[0]
  if (!port) throw new Error('Missing chat message port')
  const receive = (data: unknown, target: EventTarget = port) => {
    act(() => {
      target.dispatchEvent(new MessageEvent('message', { data }))
    })
  }
  receive('ready')
  return { view, frame, port, ports, receive }
}

afterEach(() => {
  refreshSite.mockReset()
  refreshSite.mockResolvedValue({ data: site })
  vi.unstubAllGlobals()
  cleanup()
  vi.restoreAllMocks()
  vi.useRealTimers()
  vi.mocked(reloadDocument).mockClear()
})

it('waits for a fresh open after payment or minimization and times out a stalled resume', async () => {
  vi.useFakeTimers()
  const { view, frame, port, ports, receive } = await connect()
  expect(view.queryByRole('status')).toBeNull()
  view.rerender(panel(true))
  expect(port.postMessage).toHaveBeenLastCalledWith('close')
  act(() => vi.advanceTimersByTime(20000))
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  refreshSite.mockImplementationOnce(async () => {
    await pending
    return { data: site }
  })
  view.rerender(panel())
  expect(port.postMessage).toHaveBeenLastCalledWith('close')
  await act(async () => release())
  expect(port.postMessage).toHaveBeenLastCalledWith({ open: 1 })
  expect(view.container.querySelector('iframe')).toBe(frame)
  receive('ready')
  expect(view.getByRole('status')).toBeTruthy()
  receive({ state: 'ready', request: 1 })
  expect(view.queryByRole('status')).toBeNull()
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  })
  expect(port.postMessage).toHaveBeenLastCalledWith({ open: 2 })
  receive({ state: 'minimize', request: 1 })
  receive({ state: 'ready', request: 1 })
  expect(view.getByRole('status')).toBeTruthy()
  act(() => vi.advanceTimersByTime(15000))
  expect(view.getByRole('alert')).toBeTruthy()
  expect(port.close).toHaveBeenCalledOnce()
  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Try again' }))
  })
  const next = view
    .getByRole('dialog')
    .querySelector('iframe') as HTMLIFrameElement
  expect(next).toBeTruthy()
  expect(next).not.toBe(frame)
  if (!next.contentWindow) throw new Error('Missing retry frame window')
  const send = vi
    .spyOn(next.contentWindow, 'postMessage')
    .mockImplementation(() => {})
  fireEvent.load(next)
  expect(send).toHaveBeenCalledOnce()
  const retryPort = ports[1]
  if (!retryPort) throw new Error('Missing retry message port')
  receive('ready', retryPort)
  expect(view.queryByRole('status')).toBeNull()
})

it('hides a cached page and revalidates the login and site by reloading on restore', async () => {
  const { view, port } = await connect()
  const original = window
  original.dispatchEvent(
    new PageTransitionEvent('pagehide', { persisted: true })
  )
  expect(port.close).toHaveBeenCalledOnce()
  expect(view.queryByRole('dialog')).toBeNull()
  const reload = vi.mocked(reloadDocument)
  original.dispatchEvent(
    new PageTransitionEvent('pageshow', { persisted: true })
  )
  expect(reload).toHaveBeenCalledOnce()
})

it('offers the main site Telegram link to visitors and never on a subsite', async () => {
  const offline = { ...site, chat_origin: '' }
  refreshSite.mockResolvedValueOnce({ data: offline })
  const view = render(panel(false, offline))
  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  })
  expect(
    view.getByRole('link', { name: 'Contact on Telegram' }).getAttribute('href')
  ).toBe(site.telegram_url)
  view.rerender(panel(false, { ...offline, site_id: 24 }))
  expect(view.queryByRole('link', { name: 'Contact on Telegram' })).toBeNull()
  view.rerender(panel(false, { ...offline, telegram_url: 'javascript:bad' }))
  expect(view.queryByRole('link', { name: 'Contact on Telegram' })).toBeNull()
})

it('includes the site check in the opening deadline and ignores its late response', async () => {
  vi.useFakeTimers()
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  refreshSite.mockImplementationOnce(async () => {
    await pending
    return { data: site }
  })
  const view = render(panel())
  fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  expect(view.getByRole('status')).toBeTruthy()
  expect(view.container.querySelector('iframe')).toBeNull()
  act(() => vi.advanceTimersByTime(15_000))
  expect(view.getByRole('alert')).toBeTruthy()
  await act(async () => release())
  expect(view.container.querySelector('iframe')).toBeNull()
  expect(view.getByRole('alert')).toBeTruthy()
})

it('keeps the existing conversation hidden if revalidation is offline and resumes it on retry', async () => {
  const { view, frame, port, receive } = await connect()
  view.rerender(panel(true))
  refreshSite.mockRejectedValueOnce(new Error('offline'))
  await act(async () => view.rerender(panel()))
  expect(view.getByRole('alert')).toBeTruthy()
  expect(port.postMessage).toHaveBeenLastCalledWith('close')
  expect(frame.isConnected).toBe(true)
  expect(frame.closest('[hidden]')).toBeTruthy()
  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Try again' }))
  })
  expect(port.postMessage).toHaveBeenLastCalledWith({ open: 1 })
  receive({ state: 'ready', request: 1 })
  expect(view.container.querySelector('iframe')).toBe(frame)
  expect(frame.closest('[hidden]')).toBeNull()
})
it('preserves unread count when site revalidation fails while reopening', async () => {
  const { view, receive } = await connect()
  receive({ unread: 7 })
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
  let failCheck!: (error: Error) => void
  const pendingCheck = new Promise<{
    data: AdtySite | undefined
    isSuccess: boolean
  }>((_resolve, reject) => {
    failCheck = reject
  })
  refreshSite.mockImplementationOnce(() => pendingCheck)

  fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  receive({ unread: 0 })
  await act(async () => {
    failCheck(new Error('offline'))
    await Promise.resolve()
  })

  expect(view.getByRole('alert')).toBeTruthy()
  receive({ state: 'ready', request: 1 })
  expect(view.getByRole('alert')).toBeTruthy()
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
  expect(view.getByRole('status').textContent).toBe('7')
})

it('preserves unread count when revalidation finds changed chat settings', async () => {
  const { view, receive } = await connect()
  receive({ unread: 4 })
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
  refreshSite.mockResolvedValueOnce({
    data: { ...site, salesmartly_project: 'project_4_5_6' },
  })

  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  })

  expect(view.queryByRole('dialog')).toBeNull()
  receive({ unread: 0 })
  expect(view.getByRole('status').textContent).toBe('4')
})

it('preserves unread count when the SDK rejects a re-open', async () => {
  const { view, receive } = await connect()
  receive({ unread: 9 })
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))

  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  })
  expect(view.getByRole('status')).toBeTruthy()
  receive({ state: 'failed', request: 1 })
  expect(view.getByRole('alert')).toBeTruthy()
  receive({ unread: 0 })
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
  expect(view.getByRole('status').textContent).toBe('9')
})

it('clears unread count only after the matching successful re-open acknowledgement', async () => {
  const { view, receive } = await connect()
  receive({ unread: 5 })
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))

  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  })
  receive({ unread: 0 })
  receive({ state: 'ready', request: 0 })
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
  expect(view.getByRole('status').textContent).toBe('5')

  await act(async () => {
    fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
  })
  receive({ state: 'ready', request: 2 })
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
  expect(view.queryByRole('status')).toBeNull()
  receive({ unread: 6 })
  receive({ unread: 0 })
  expect(view.getByRole('status').textContent).toBe('6')
})

it('accepts a zero unread count from a visible, acknowledged conversation', async () => {
  const { view, receive } = await connect()
  receive({ unread: 7 })
  receive({ unread: 0 })
  fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
  expect(view.queryByRole('status')).toBeNull()
})

it('revalidates even a never-opened launcher on BFCache restore', () => {
  render(panel())
  window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }))
  expect(reloadDocument).toHaveBeenCalledOnce()
})

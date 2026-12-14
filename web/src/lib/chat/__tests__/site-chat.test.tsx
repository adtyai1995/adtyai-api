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
  createRoute,
  createRouter,
  RouterProvider,
  RouterContextProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  fireEvent,
  render,
  waitFor,
} from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { reloadDocument } from '@/lib/reload-document'
import { useAdtyUiStore } from '@/stores/adty-ui-store'
import { useAuthStore } from '@/stores/auth-store'

import { ChatAction } from '../chat-action'
import { SiteChat } from '../site-chat'

const site = vi.hoisted(() => ({
  site_id: 0,
  chat_provider: 'salesmartly',
  chat_origin: 'https://chat.example.net',
  salesmartly_project: 'project_12_34_56',
  tawk_property_id: 'test_site',
  tawk_widget_id: 'test_widget',
  support_contact: 'support@example.org',
}))
const refetch = vi.hoisted(() =>
  vi.fn(async () => ({ data: site, isSuccess: true }))
)
vi.mock('@/lib/adty-site', () => ({
  useAdtySite: () => ({ data: site, dataUpdatedAt: Date.now(), refetch }),
}))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}))

vi.mock('@/lib/reload-document', () => ({ reloadDocument: vi.fn() }))

function login(id: number, role = 1) {
  act(() =>
    useAuthStore.getState().auth.setUser({
      id,
      role,
      username: 'customer',
      email: 'private@example.com',
    })
  )
}

const testRouter = createRouter({
  routeTree: createRootRoute(),
  history: createMemoryHistory(),
})
function app(path = '/support') {
  return (
    <RouterContextProvider router={testRouter}>
      {chat(path)}
    </RouterContextProvider>
  )
}
function chat(path: string) {
  return (
    <SiteChat pathname={path}>{path === '/support' && <ChatAction />}</SiteChat>
  )
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  vi.mocked(reloadDocument).mockClear()
  delete document.documentElement.dataset.adtyTawkLoaded
  delete window.Tawk_API
  vi.useRealTimers()
  site.tawk_widget_id = 'test_widget'
  site.site_id = 0
  useAuthStore.getState().auth.reset()
  useAdtyUiStore.getState().setPaymentDialogOpen(false)
  site.chat_provider = 'salesmartly'
  site.chat_origin = 'https://chat.example.net'
})

describe('Site chat', () => {
  it('keeps old Tawk links, honors off, and does not start a second provider', () => {
    login(1)
    site.chat_provider = ''
    const view = render(app())
    expect(view.getAllByRole('link')).toHaveLength(1)
    expect(
      view.getByRole('link', { name: 'Live chat' }).getAttribute('href')
    ).toBe('https://tawk.to/chat/test_site/test_widget')
    view.rerender(app('/wallet'))
    expect(
      view.getByRole('link', { name: 'Support' }).getAttribute('href')
    ).toBe('https://tawk.to/chat/test_site/test_widget')
    site.chat_provider = 'off'
    view.rerender(app())
    expect(view.container.childElementCount).toBe(0)
    site.chat_provider = 'salesmartly'
    view.rerender(app())
    expect(view.queryByRole('link')).toBeNull()
    expect(document.querySelector('#adty-tawk-script,iframe')).toBeNull()
    login(2)
    expect(view.getAllByRole('button', { name: 'Live chat' })).toHaveLength(1)
  })

  it('lets signed-in customers choose a new ticket from chat without auto-submitting', async () => {
    vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
    login(1)
    const root = createRootRoute()
    const wallet = createRoute({
      getParentRoute: () => root,
      path: '/wallet',
      component: () => chat('/wallet'),
    })
    const support = createRoute({
      getParentRoute: () => root,
      path: '/support',
      component: () => (
        <SiteChat pathname='/support'>
          <div id='tickets'>Ticket list</div>
          <ChatAction />
        </SiteChat>
      ),
    })
    const router = createRouter({
      routeTree: root.addChildren([wallet, support]),
      history: createMemoryHistory({ initialEntries: ['/wallet'] }),
    })
    const view = render(<RouterProvider router={router} />)

    expect(view.container.querySelector('iframe')).toBeNull()
    fireEvent.click(await view.findByRole('button', { name: 'Live chat' }))
    const ticket = await view.findByRole('link', { name: 'Submit ticket' })
    expect(ticket.getAttribute('href')).toBe('/support#new-ticket')
    fireEvent.click(ticket)
    expect(await view.findByText('Ticket list')).toBeTruthy()
    expect(view.getAllByRole('button', { name: 'Live chat' })).toHaveLength(1)
    expect(view.queryByRole('dialog')).toBeNull()
    expect(router.state.location.hash).toBe('new-ticket')
  })

  it('retires guest, account and session frames while keeping customer and team chat available', async () => {
    const view = render(app('/sign-in'))
    const open = async () => {
      await act(async () => {
        fireEvent.click(view.getByRole('button', { name: 'Live chat' }))
      })
      const frame = view.container.querySelector('iframe')
      if (!frame) throw new Error('Missing customer frame')
      return frame
    }
    const guest = await open()
    expect(
      view
        .getByRole('link', { name: 'Sign in to submit a ticket' })
        .getAttribute('href')
    ).toBe('/support#new-ticket')
    login(8)
    expect(guest.isConnected).toBe(false)
    const first = await open()
    login(9)
    expect(first.isConnected).toBe(false)
    const team = {
      id: 9,
      role: 1,
      username: 'team',
      adty_has_team: true,
      is_team_employee: true,
    }
    act(() => useAuthStore.getState().auth.setUser(team))
    const staff = await open()
    const setSession = (sid: string) =>
      act(() =>
        useAuthStore.getState().auth.setBundle({
          user: team,
          access_token: 'test',
          token_type: 'Bearer',
          access_expires_at: 100,
          session: {
            sid,
            current: true,
            login_method: 'password',
            ip: '',
            user_agent: '',
            created_at: 0,
            last_active_at: 0,
            expires_at: 100,
          },
        })
      )
    setSession('first')
    expect(staff.isConnected).toBe(false)
    const previous = await open()
    setSession('second')
    expect(previous.isConnected).toBe(false)
    const current = await open()
    act(() => useAuthStore.getState().auth.reset())
    expect(current.isConnected).toBe(false)
    expect(view.getByRole('button', { name: 'Live chat' })).toBeTruthy()
  })

  it.each(['salesmartly', 'tawk'])(
    'hides %s on sensitive routes and for management accounts',
    (provider) => {
      site.chat_provider = provider
      const view = render(app('/sign-up'))
      expect(view.container.childElementCount).toBeGreaterThan(0)
      for (const path of [
        '/otp',
        '/forgot-password',
        '/reset',
        '/user/reset/',
        '/security',
        '/setup',
        '/site-staff',
        '/system-settings',
        '/site-owner/overview',
      ]) {
        view.rerender(app(path))
        expect(view.container.childElementCount).toBe(0)
      }
      view.rerender(app('/wallet'))
      for (const account of [
        { role: 10 },
        { role: 100 },
        { role: 1, staff_site_id: 42 },
        { role: 1, adty_site_owner: true },
        { role: 1, adty_archived_site_owner: true },
      ]) {
        act(() =>
          useAuthStore
            .getState()
            .auth.setUser({ id: 1, username: 'manager', ...account })
        )
        expect(view.container.childElementCount).toBe(0)
      }
    }
  )

  it('opens on demand, keeps a single frame across routes and payments, and discards it on account change', async () => {
    const view = render(app())
    const consult = view.getByRole('button', { name: 'Live chat' })
    await act(async () => {
      fireEvent.click(consult)
    })
    const frame = view.container.querySelector('iframe') as HTMLIFrameElement
    expect(frame.getAttribute('src')).toBe(site.chat_origin)
    expect(frame.getAttribute('referrerpolicy')).toBe('no-referrer')
    if (!frame.contentWindow) throw new Error('Missing chat window')
    const send = vi
      .spyOn(frame.contentWindow, 'postMessage')
      .mockImplementation(() => {})
    fireEvent.load(frame)
    expect(send).toHaveBeenCalledWith(
      { type: 'adty-chat', project: site.salesmartly_project },
      { targetOrigin: site.chat_origin, transfer: [expect.anything()] }
    )
    const channel = send.mock.calls[0][1]?.transfer?.[0] as MessagePort
    channel.postMessage('ready')
    await waitFor(() => expect(view.queryByRole('status')).toBeNull())
    view.rerender(app('/wallet'))
    act(() => useAdtyUiStore.getState().setPaymentDialogOpen(true))
    expect(view.queryByRole('dialog')).toBeNull()
    expect(view.queryByRole('button')).toBeNull()
    act(() => useAdtyUiStore.getState().setPaymentDialogOpen(false))
    expect(view.container.querySelector('iframe')).toBe(frame)
    fireEvent.click(view.getByRole('button', { name: 'Minimize chat' }))
    channel.postMessage({ unread: 7 })
    expect(
      await view.findByText('7', { selector: '[role=status]' })
    ).toBeTruthy()
    view.rerender(app())
    expect(
      view.getByRole('button', { name: 'Live chat' }).textContent
    ).toContain('7')
    expect(view.container.querySelector('iframe')).toBe(frame)
    login(2, 10)
    expect(frame.isConnected).toBe(false)
    expect(view.queryByRole('status')).toBeNull()
    expect(view.queryByRole('dialog')).toBeNull()
    channel.close()
  })

  it('keeps chat paused until payment and all active verification dialogs close', () => {
    const view = render(app())
    const { beginVerification, setPaymentDialogOpen } =
      useAdtyUiStore.getState()
    let closeFirst!: () => void
    let closeSecond!: () => void
    act(() => {
      closeFirst = beginVerification()
      closeSecond = beginVerification()
    })
    expect(view.queryByRole('button')).toBeNull()
    act(closeFirst)
    expect(view.queryByRole('button')).toBeNull()
    act(() => {
      setPaymentDialogOpen(true)
      closeSecond()
    })
    expect(view.queryByRole('button')).toBeNull()
    act(() => setPaymentDialogOpen(false))
    expect(view.getByRole('button', { name: 'Live chat' })).toBeTruthy()
  })

  it('rechecks the session on BFCache restore even for a direct Tawk link', () => {
    site.chat_provider = 'tawk'
    login(1)
    const view = render(app('/wallet'))
    expect(view.getByRole('link')).toBeTruthy()
    window.dispatchEvent(
      new PageTransitionEvent('pageshow', { persisted: true })
    )
    expect(reloadDocument).toHaveBeenCalledOnce()
  })

  it('discards a guest conversation when the host changes sites with the same project', async () => {
    const view = render(app('/'))
    await act(async () => {
      fireEvent.click(view.getAllByRole('button', { name: 'Live chat' })[0])
    })
    const frame = view.container.querySelector('iframe')
    if (!frame) throw new Error('Missing chat frame')
    view.rerender(app('/pricing'))
    expect(view.container.querySelector('iframe')).toBe(frame)
    site.site_id = 27
    view.rerender(app('/pricing'))
    expect(frame.isConnected).toBe(false)
    expect(view.queryByRole('dialog')).toBeNull()
    await act(async () => {
      fireEvent.click(view.getAllByRole('button', { name: 'Live chat' })[0])
    })
    expect(view.container.querySelector('iframe')).not.toBe(frame)
  })

  it.each(['site', 'widget', 'shutdown'])(
    'tears down the public Tawk embed before reloading after a %s change',
    (change) => {
      vi.useFakeTimers()
      refetch.mockClear()
      site.chat_provider = 'tawk'
      const view = render(app('/'))
      expect(document.querySelector('#adty-tawk-script')).toBeTruthy()
      act(() => vi.advanceTimersByTime(15_000))
      expect(refetch).toHaveBeenCalledOnce()
      const reload = vi.mocked(reloadDocument)
      if (change === 'site') site.site_id = 42
      else if (change === 'widget') site.tawk_widget_id = 'reassigned'
      else site.chat_provider = 'off'
      view.rerender(app('/'))
      expect(document.querySelector('#adty-tawk-script')).toBeNull()
      expect(reload).toHaveBeenCalledOnce()
    }
  )

  it('retires a public Tawk document entering the back-forward cache and reloads on restore', () => {
    site.chat_provider = 'tawk'
    const hideWidget = vi.fn()
    const shutdown = vi.fn()
    window.Tawk_API = { hideWidget, shutdown }
    render(app('/'))
    const original = window
    const reload = vi.mocked(reloadDocument)
    original.dispatchEvent(
      new PageTransitionEvent('pagehide', { persisted: true })
    )
    expect(hideWidget).toHaveBeenCalledOnce()
    expect(shutdown).toHaveBeenCalledOnce()
    expect(document.querySelector('#adty-tawk-script')).toBeNull()
    original.dispatchEvent(
      new PageTransitionEvent('pageshow', { persisted: true })
    )
    expect(reload).toHaveBeenCalledOnce()
  })

  it('rejects the application origin and gives only local support options on timeout', async () => {
    vi.useFakeTimers()
    site.chat_origin = window.location.origin
    const view = render(app())
    await act(async () => {
      fireEvent.click(view.getAllByRole('button', { name: 'Live chat' })[0])
    })
    expect(view.container.querySelector('iframe')).toBeNull()
    expect(view.getByText(site.support_contact)).toBeTruthy()
    expect(view.getByText(site.support_contact)).toBeTruthy()
    site.chat_origin = 'https://chat.example.net'
    view.rerender(app())
    await act(async () => {
      fireEvent.click(view.getAllByRole('button', { name: 'Live chat' })[0])
    })
    act(() => vi.advanceTimersByTime(15000))
    expect(view.container.querySelector('iframe')).toBeNull()
    await act(async () => {
      fireEvent.click(view.getByRole('button', { name: 'Try again' }))
    })
    expect(view.container.querySelector('iframe')).toBeTruthy()
  })
})

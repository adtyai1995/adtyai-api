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
import { QueryClient } from '@tanstack/react-query'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import axios from 'axios'
import { afterEach, expect, it, vi } from 'vitest'

import { AffiliateBanner } from '@/features/marketing/home/components/affiliate-banner'
import {
  ReferralEntryConfirmed,
  useReferralEntryConfirmation,
} from '@/hooks/use-public-referral-entry'
import { useSidebarData } from '@/hooks/use-sidebar-data'
import { useTopNavLinks } from '@/hooks/use-top-nav-links'
import { api } from '@/lib/api'
import {
  bootstrapAuthentication,
  clearAuthentication,
} from '@/lib/auth-session'
import { Route as MyTeamRoute } from '@/routes/_authenticated/my-team'
import { Route as ReferralRoute } from '@/routes/_authenticated/referral'
import { Route as AffiliateRoute } from '@/routes/affiliate'
import { useAuthStore } from '@/stores/auth-store'

import { getReferralProfile } from '../api'
import {
  refreshReferralEligibility,
  watchReferralEligibility,
} from '../lib/eligibility'

const person = {
  id: 77,
  username: 'customer',
  role: 1,
  adty_referral_enabled: true,
}
const leader = {
  ...person,
  adty_has_team: true,
  adty_team_referral_excluded: true,
}
const client = new QueryClient({
  defaultOptions: { queries: { retry: false } },
})
const context = {
  context: { queryClient: client },
  location: { href: '/referral' },
} as never
function pendingSelf() {
  type Response = { data: { success: boolean; data: typeof person } }
  let resolve!: (response: Response) => void
  const promise = new Promise<Response>((done) => {
    resolve = done
  })
  return { promise, resolve }
}
vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: { adty_referral_enabled: true } }),
}))
vi.mock('@/hooks/use-sidebar-badges', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/hooks/use-sidebar-badges')>()),
  useSidebarBadges: () => ({ counts: {}, badge: () => undefined }),
}))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  clearAuthentication(false)
  client.clear()
})

it('redirects a newly assigned leader before loading the personal referral page from a stale session', async () => {
  useAuthStore.getState().auth.setUser(person)
  client.setQueryData(['status'], { adty_referral_enabled: true })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: leader },
  })
  await expect(
    ReferralRoute.options.beforeLoad?.(context)
  ).rejects.toMatchObject({ options: { to: '/my-team' } })
  expect(useAuthStore.getState().auth.user?.adty_team_referral_excluded).toBe(
    true
  )
})

it('checks the same live eligibility before opening the public promotion page as a signed-in customer', async () => {
  useAuthStore.getState().auth.setUser(person)
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: leader },
  })
  await expect(async () =>
    AffiliateRoute.options.beforeLoad?.(context)
  ).rejects.toMatchObject({ isNotFound: true })
})

function PublicReferralEntries() {
  const links = useTopNavLinks()
  return (
    <>
      {links.some((item) => item.href === '/affiliate') && (
        <a href='/affiliate'>Referral menu</a>
      )}
      <AffiliateBanner open rate={10} />
    </>
  )
}

it('rechecks each navigation before exposing the menus to a signed-in customer in a focused tab', async () => {
  useAuthStore.getState().auth.setUser(person)
  const first = pendingSelf()
  const next = pendingSelf()
  const get = vi
    .spyOn(api, 'get')
    .mockReturnValueOnce(first.promise)
    .mockReturnValueOnce(next.promise)
  function SidebarEntry() {
    const sidebar = useSidebarData()
    return sidebar.navGroups.some((group) =>
      group.items.some((item) => 'url' in item && item.url === '/referral')
    ) ? (
      <a href='/referral'>Personal referrals</a>
    ) : null
  }
  function Page({ pathname }: { pathname: string }) {
    const confirmed = useReferralEntryConfirmation(client, pathname)
    return (
      <ReferralEntryConfirmed.Provider value={confirmed}>
        <PublicReferralEntries />
        <SidebarEntry />
      </ReferralEntryConfirmed.Provider>
    )
  }
  const entries = () =>
    document.querySelectorAll('a[href="/affiliate"], a[href="/referral"]')
  const page = render(<Page pathname='/pricing' />)
  expect(entries()).toHaveLength(0)
  await act(async () =>
    first.resolve({ data: { success: true, data: person } })
  )
  await waitFor(() => expect(entries()).toHaveLength(3))
  page.rerender(<Page pathname='/' />)
  expect(entries()).toHaveLength(0)
  await act(async () => next.resolve({ data: { success: true, data: leader } }))
  await waitFor(() =>
    expect(useAuthStore.getState().auth.user?.adty_team_referral_excluded).toBe(
      true
    )
  )
  expect(entries()).toHaveLength(0)
  expect(get).toHaveBeenCalledTimes(2)
})

it('restores a team session without a session hint before showing either public referral entry', async () => {
  useAuthStore.getState().auth.reset('idle')
  const expires = Math.floor(Date.now() / 1000) + 3600
  vi.spyOn(axios.Axios.prototype, 'request').mockResolvedValue({
    status: 200,
    data: {
      success: true,
      data: {
        access_token: 'current-token',
        access_expires_at: expires,
        token_type: 'Bearer',
        user: leader,
        session: {
          sid: 'team-session',
          current: true,
          login_method: 'password',
          ip: '',
          user_agent: '',
          created_at: 1,
          last_active_at: 1,
          expires_at: expires,
        },
      },
    },
  })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: leader },
  })
  expect((await bootstrapAuthentication()).kind).toBe('anonymous')
  render(<PublicReferralEntries />)
  expect(document.querySelectorAll('a[href="/affiliate"]')).toHaveLength(0)
  await waitFor(() =>
    expect(useAuthStore.getState().auth.user?.id).toBe(leader.id)
  )
  expect(document.querySelectorAll('a[href="/affiliate"]')).toHaveLength(0)
  await expect(
    AffiliateRoute.options.beforeLoad?.(context)
  ).rejects.toMatchObject({ isNotFound: true })
  expect(useAuthStore.getState().auth.user?.id).toBe(leader.id)
})

it('shows the public referral entries once the server confirms a guest', async () => {
  useAuthStore.getState().auth.reset('idle')
  vi.spyOn(axios.Axios.prototype, 'request').mockResolvedValue({
    status: 401,
    data: {},
  })
  render(<PublicReferralEntries />)
  expect(document.querySelectorAll('a[href="/affiliate"]')).toHaveLength(0)
  await waitFor(() =>
    expect(document.querySelectorAll('a[href="/affiliate"]')).toHaveLength(2)
  )
})

it('opens team history on re-entry once the first pre-team commission has settled', async () => {
  const former = { ...person, adty_team_referral_excluded: true }
  useAuthStore.getState().auth.setUser(former)
  const current = { ...former, adty_has_legacy_main_commissions: true }
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: current },
  })
  await MyTeamRoute.options.beforeLoad?.(context)
  expect(useAuthStore.getState().auth.user).toMatchObject(current)
})

it('removes both menu links and cached invite codes when a customer returns to the tab', async () => {
  useAuthStore.getState().auth.setUser(person)
  const request = pendingSelf()
  const get = vi.spyOn(api, 'get').mockReturnValue(request.promise)
  const profileKey = ['referral', 'profile', { authUserId: person.id }]
  const siteKey = ['adty-site-referral', 'profile', { authUserId: person.id }]
  client.setQueryData(profileKey, { invite_code: 'old' })
  client.setQueryData(siteKey, { invite_url: '/?ref=old' })
  const stop = watchReferralEligibility(client)
  try {
    function Navigation() {
      const top = useTopNavLinks()
      const sidebar = useSidebarData()
      return (
        <>
          {top.some((item) => item.href === '/affiliate') &&
            'Top referral link'}
          {sidebar.navGroups.some((group) =>
            group.items.some(
              (item) => 'url' in item && item.url === '/referral'
            )
          ) && ' Sidebar referral link'}
        </>
      )
    }
    render(
      <ReferralEntryConfirmed.Provider value>
        <Navigation />
      </ReferralEntryConfirmed.Provider>
    )
    expect(
      screen.getByText(/Top referral link.*Sidebar referral link/)
    ).toBeTruthy()
    window.dispatchEvent(new Event('focus'))
    document.dispatchEvent(new Event('visibilitychange'))
    const directEntry = ReferralRoute.options.beforeLoad?.(context)
    const rejection = expect(directEntry).rejects.toMatchObject({
      options: { to: '/my-team' },
    })
    await act(async () =>
      request.resolve({ data: { success: true, data: leader } })
    )
    await rejection
    expect(get).toHaveBeenCalledTimes(1)
    expect(screen.queryByText(/referral link/)).toBeNull()
    expect(client.getQueryData(profileKey)).toBeUndefined()
    expect(client.getQueryData(siteKey)).toBeUndefined()
  } finally {
    stop()
  }
})

it.each(['logout', 'switch'])(
  'ignores the previous user response after %s',
  async (action) => {
    useAuthStore.getState().auth.setUser(person)
    const request = pendingSelf()
    const replacement = { ...person, id: 78, username: 'other' }
    vi.spyOn(api, 'get')
      .mockReturnValueOnce(request.promise)
      .mockResolvedValue({ data: { success: true, data: replacement } })
    const reading = refreshReferralEligibility(client)
    useAuthStore
      .getState()
      .auth.setUser(action === 'switch' ? replacement : null)
    request.resolve({ data: { success: true, data: leader } })
    await reading
    expect(useAuthStore.getState().auth.user).toEqual(
      action === 'switch' ? replacement : null
    )
  }
)

it('a denied profile supersedes an older pending self read and loads team history flags', async () => {
  useAuthStore.getState().auth.setUser(person)
  const old = pendingSelf()
  const denial = {
    success: false,
    message_key:
      'Team accounts cannot participate in personal referral programs',
  }
  const get = vi
    .spyOn(api, 'get')
    .mockReturnValueOnce(old.promise)
    .mockResolvedValueOnce({ data: denial })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { ...leader, adty_has_legacy_main_commissions: true },
      },
    })
  const earlier = refreshReferralEligibility(client).catch(() => {})
  const reading = client.fetchQuery({
    queryKey: ['referral', 'profile'],
    queryFn: getReferralProfile,
  })
  await expect(reading).rejects.toBeTruthy()
  await waitFor(() => expect(get).toHaveBeenCalledTimes(3))
  old.resolve({ data: { success: true, data: person } })
  await earlier
  expect(useAuthStore.getState().auth.user).toMatchObject({
    adty_team_referral_excluded: true,
    adty_has_legacy_main_commissions: true,
  })
})

it('keeps newer team flags when an earlier self request returns for the same session', async () => {
  useAuthStore.getState().auth.setUser(person)
  const old = pendingSelf()
  vi.spyOn(api, 'get').mockReturnValueOnce(old.promise)
  const reading = refreshReferralEligibility(client)
  useAuthStore.getState().auth.setUser(leader)
  old.resolve({ data: { success: true, data: person } })
  await reading
  expect(useAuthStore.getState().auth.user).toMatchObject(leader)
})

it('applies an explicit team denial even when the follow-up identity request fails', async () => {
  useAuthStore.getState().auth.setUser(person)
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: {
        success: false,
        message_key:
          'Team accounts cannot participate in personal referral programs',
      },
    })
    .mockRejectedValueOnce(new Error('offline'))
  await expect(
    client.fetchQuery({
      queryKey: ['referral', 'profile'],
      queryFn: getReferralProfile,
    })
  ).rejects.toBeTruthy()
  expect(useAuthStore.getState().auth.user?.adty_team_referral_excluded).toBe(
    true
  )
})

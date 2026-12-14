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
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  fireEvent,
  render,
  waitFor,
} from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { Route as otpRoute } from '@/routes/(auth)/otp'
import { useAuthStore } from '@/stores/auth-store'

import { authRedirectSearch } from '../lib/auth-redirect'
import { SignIn } from '../sign-in'
import { SignUp } from '../sign-up'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}))
vi.mock('@/hooks/use-status', () => ({ useStatus: () => ({ status: {} }) }))
vi.mock('../auth-layout', () => ({
  AuthLayout: ({ children }: { children: ReactNode }) => children,
}))
vi.mock('../components/terms-footer', () => ({ TermsFooter: () => null }))
vi.mock('../api', () => ({
  register: async () => ({ success: true }),
  login: async () => ({
    success: true,
    data: {
      require_verification: true,
      flow_token: 'controlled',
      expires_at: Date.now() / 1000 + 60,
      methods: [{ method: '2fa', available: true }],
    },
  }),
}))
const verification = vi.hoisted(() => ({
  requestLoginVerification: vi.fn(),
  cancel: vi.fn(),
}))
vi.mock('../secure-verification', () => ({
  useSecureVerification: () => verification,
  SecureVerificationDialog: () => null,
}))
vi.mock('@/lib/api', async (original) => ({
  ...(await original<typeof import('@/lib/api')>()),
  applyAuthBundle: vi.fn(),
}))

afterEach(() => {
  cleanup()
  verification.requestLoginVerification.mockReset()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

function authPage(entry = '/sign-in?redirect=%2Fsupport%23new-ticket') {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '(auth)' })
  const signIn = createRoute({
    getParentRoute: () => auth,
    path: 'sign-in',
    validateSearch: authRedirectSearch,
    component: SignIn,
  })
  const signUp = createRoute({
    getParentRoute: () => auth,
    path: 'sign-up',
    validateSearch: authRedirectSearch,
    component: SignUp,
  })
  const otp = createRoute({
    getParentRoute: () => auth,
    path: 'otp',
    component: otpRoute.options.component,
    validateSearch: otpRoute.options.validateSearch,
  })
  const support = createRoute({
    getParentRoute: () => root,
    path: 'support',
    component: () => null,
  })
  const pricing = createRoute({
    getParentRoute: () => root,
    path: 'pricing',
    component: () => <div>Pricing</div>,
  })
  const router = createRouter({
    routeTree: root.addChildren([
      auth.addChildren([signIn, signUp, otp]),
      pricing,
      support,
    ]),
    history: createMemoryHistory({
      initialEntries: ['/pricing', entry],
    }),
  })
  const view = render(
    <QueryClientProvider client={new QueryClient()}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return { view, router }
}

it.each(['finish', 'cancel'])(
  'returns to the new ticket after registration, sign-in and OTP: %s',
  async (action) => {
    const { view, router } = authPage()
    fireEvent.click(await view.findByRole('link', { name: 'Sign up' }))
    const submit = await view.findByRole('button', { name: 'Create account' })
    const target = { redirect: '/support#new-ticket' }
    expect(router.state.location.search).toMatchObject(target)
    const enter = (label: string, value: string) =>
      fireEvent.change(view.getByLabelText(label, { selector: 'input' }), {
        target: { value },
      })
    enter('Username', 'ticket_test')
    enter('Password', 'Example-Only-27')
    enter('Confirm password', 'Example-Only-27')
    fireEvent.click(submit)
    const login = await view.findByRole('button', { name: 'Sign in' })
    expect(router.state.location.search).toMatchObject(target)
    verification.requestLoginVerification.mockResolvedValueOnce(
      action === 'finish' ? { user: { id: 5 } } : null
    )
    enter('Username or Email', 'ticket_test')
    enter('Password', 'Example-Only-27')
    fireEvent.click(login)
    await waitFor(() =>
      expect(verification.requestLoginVerification).toHaveBeenCalledOnce()
    )
    if (action === 'finish') {
      await waitFor(() =>
        expect(router.state.location.href).toBe('/support#new-ticket')
      )
    } else {
      await waitFor(() =>
        expect(router.state.location.pathname).toBe('/sign-in')
      )
      expect(router.state.location.search).toMatchObject(target)
    }
    expect(useAuthStore.getState().auth.pendingLoginVerification).toBeNull()
    await act(async () => router.history.back())
    expect(await view.findByText('Pricing')).toBeTruthy()
  }
)

it('does not leave a second ticket redirect behind when switching from sign-up to sign-in', async () => {
  const { view, router } = authPage('/sign-up?redirect=%2Fsupport%23new-ticket')
  fireEvent.click(await view.findByRole('link', { name: 'Sign in' }))
  await view.findByRole('button', { name: 'Sign in' })
  expect(router.state.location.search).toMatchObject({
    redirect: '/support#new-ticket',
  })
  await act(async () => router.history.back())
  expect(await view.findByText('Pricing')).toBeTruthy()
})

it('keeps only the safe ticket target after OTP reload and requires a fresh sign-in', async () => {
  const { view, router } = authPage()
  verification.requestLoginVerification.mockReturnValueOnce(
    new Promise(() => {})
  )
  const login = await view.findByRole('button', { name: 'Sign in' })
  fireEvent.change(view.getByLabelText('Username or Email'), {
    target: { value: 'ticket_test' },
  })
  fireEvent.change(view.getByLabelText('Password', { selector: 'input' }), {
    target: { value: 'Example-Only-27' },
  })
  fireEvent.click(login)
  await waitFor(() =>
    expect(verification.requestLoginVerification).toHaveBeenCalledOnce()
  )
  const otp = router.state.location
  expect(otp.pathname).toBe('/otp')
  expect(otp.search).toEqual({ redirect: '/support#new-ticket' })
  expect(JSON.stringify([otp.state, sessionStorage, localStorage])).not.toMatch(
    /controlled|Example-Only-27/
  )
  expect(
    view.getByRole('link', { name: 'Re-login' }).getAttribute('href')
  ).toBe('/sign-in?redirect=%2Fsupport%23new-ticket')
  expect(useAuthStore.getState().auth.pendingLoginVerification).toBeNull()
  view.unmount()

  const refreshed = authPage(otp.href)
  await refreshed.view.findByRole('button', { name: 'Sign in' })
  expect(refreshed.router.state.location.search).toEqual({
    redirect: '/support#new-ticket',
  })
  expect(verification.requestLoginVerification).toHaveBeenCalledOnce()
})

it('drops unsafe redirect and challenge parameters when OTP has no live handoff', async () => {
  const { view, router } = authPage(
    '/otp?redirect=%2F%2Fexample.org&flow_token=invalid'
  )
  await view.findByRole('button', { name: 'Sign in' })
  expect(router.state.location.href).toBe('/sign-in')
  expect(verification.requestLoginVerification).not.toHaveBeenCalled()
})

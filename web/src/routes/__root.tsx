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
import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import {
  createRootRouteWithContext,
  Outlet,
  redirect,
  useLocation,
  useNavigate,
} from '@tanstack/react-router'
import { lazy, Suspense, useEffect } from 'react'

import { NavigationProgress } from '@/components/navigation-progress'
import { Toaster } from '@/components/ui/sonner'
import { GeneralError } from '@/features/errors/general-error'
import { NotFoundError } from '@/features/errors/not-found-error'
import { GroupDisplaySync } from '@/features/groups/components/group-display-sync'
import { useReferralCapture } from '@/features/referral/lib/click'
import { getSetupStatus } from '@/features/setup/public-api'
import {
  ReferralEntryConfirmed,
  useReferralEntryConfirmation,
} from '@/hooks/use-public-referral-entry'
import { useSystemConfig } from '@/hooks/use-system-config'
import { loadConsoleLanguagePack } from '@/i18n/config'
import {
  bootstrapAuthentication,
  clearAuthenticatedClientState,
  clearAuthentication,
} from '@/lib/auth-session'
import { subscribeAuthSessionEvents } from '@/lib/auth-session-sync'
import { isHomePath } from '@/lib/home-langs'
import { useAdtyPrerenderCleanup } from '@/lib/home-seo/prerender-cleanup'
import { TawkChatLink, TawkWidget } from '@/lib/tawk/tawk-widget'
import { useAuthStore } from '@/stores/auth-store'

const LazyReactQueryDevtools = import.meta.env.DEV
  ? lazy(() =>
      import('@tanstack/react-query-devtools').then((mod) => ({
        default: mod.ReactQueryDevtools,
      }))
    )
  : null

const LazyTanStackRouterDevtools = import.meta.env.DEV
  ? lazy(() =>
      import('@tanstack/react-router-devtools').then((mod) => ({
        default: mod.TanStackRouterDevtools,
      }))
    )
  : null

const TAWK_PUBLIC_EXACT_PATHS = new Set([
  '/pricing',
  '/affiliate',
  '/partner',
  '/privacy-policy',
  '/user-agreement',
  '/docs',
])

const TAWK_PUBLIC_PATH_PREFIXES = ['/pricing/', '/docs/']

function isTawkAllowedPublicPathname(pathname: string): boolean {
  const normalized = (pathname.replace(/\/+$/, '') || '/').toLowerCase()
  if (isHomePath(normalized)) return true
  if (TAWK_PUBLIC_EXACT_PATHS.has(normalized)) return true
  return TAWK_PUBLIC_PATH_PREFIXES.some((prefix) =>
    normalized.startsWith(prefix)
  )
}

function hasLoadedTawkRuntime(): boolean {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return false
  }
  if (document.documentElement.dataset.adtyTawkLoaded === '1') {
    return true
  }
  if (
    document.querySelector(
      '#adty-tawk-script, script[src*="embed.tawk.to"]'
    ) !== null
  ) {
    return true
  }
  return Boolean(window.Tawk_API || window.$_Tawk)
}

function RootComponent() {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const pathname = useLocation({ select: (location) => location.pathname })

  // Load system configuration (logo, system name, etc.) from backend
  useSystemConfig({ autoLoad: true })
  // adty: ?ref= clicks and the device cookie for referral risk checks
  useReferralCapture()
  const referralEntryConfirmed = useReferralEntryConfirmation(
    queryClient,
    pathname
  )
  // adty task 9.3: drop the prerendered home page on any other page
  useAdtyPrerenderCleanup()
  // adty task 12.5: first-visit UTM, landing page and referrer for sign-up stats

  const isAuthenticated = useAuthStore((state) => Boolean(state.auth.user))
  const allowTawkWidget =
    !isAuthenticated && isTawkAllowedPublicPathname(pathname)

  useEffect(() => {
    if (!allowTawkWidget && hasLoadedTawkRuntime()) {
      window.location.assign(window.location.href)
    }
  }, [allowTawkWidget])

  useEffect(() => {
    if (isAuthenticated) {
      void loadConsoleLanguagePack()
    }
  }, [isAuthenticated])

  useEffect(
    () =>
      useAuthStore.subscribe((state, previousState) => {
        const sid = state.auth.session?.sid
        const previousSID = previousState.auth.session?.sid
        if (sid !== previousSID) {
          queryClient.clear()
        }
      }),
    [queryClient]
  )

  useEffect(
    () =>
      subscribeAuthSessionEvents((event) => {
        const currentSID = useAuthStore.getState().auth.session?.sid

        if (event.kind === 'authenticated') {
          if (event.sid === currentSID) return
          if (currentSID) {
            clearAuthentication(false)
          }
          window.location.reload()
          return
        }

        if (currentSID && event.sid === currentSID) {
          clearAuthenticatedClientState(queryClient, false)
          void navigate({ to: '/sign-in', replace: true })
        }
      }),
    [navigate, queryClient]
  )

  return (
    <>
      <NavigationProgress />
      <GroupDisplaySync />
      <ReferralEntryConfirmed.Provider value={referralEntryConfirmed}>
        <Outlet />
      </ReferralEntryConfirmed.Provider>
      <Toaster closeButton duration={5000} position='top-center' richColors />
      {allowTawkWidget ? <TawkWidget pathname={pathname} /> : <TawkChatLink />}
      {import.meta.env.DEV &&
        LazyReactQueryDevtools &&
        LazyTanStackRouterDevtools && (
          <Suspense fallback={null}>
            <LazyReactQueryDevtools buttonPosition='bottom-left' />
            <LazyTanStackRouterDevtools position='bottom-right' />
          </Suspense>
        )}
    </>
  )
}

// 同一页面会话内避免重复检查；刷新后重新校验当前服务实例。
let setupStatusChecked = false

export const Route = createRootRouteWithContext<{
  queryClient: QueryClient
}>()({
  // 应用初始化与路由解析前统一校验会话
  beforeLoad: async ({ location }) => {
    const pathname = location?.pathname || ''
    // Home HTML is generated by the current server. A positive installation
    // hint saves a round trip; missing/older HTML keeps the API fallback.
    if (
      isHomePath(pathname) &&
      typeof document !== 'undefined' &&
      document
        .querySelector('meta[name="adty-setup-complete"]')
        ?.getAttribute('content') === 'true'
    ) {
      setupStatusChecked = true
    }
    const needsSetupCheck =
      !setupStatusChecked && !pathname.startsWith('/setup')
    const authBootstrap = bootstrapAuthentication()

    // 只检查 setup 状态（如果需要）
    if (needsSetupCheck) {
      const [status] = await Promise.all([
        getSetupStatus().catch((error) => {
          if (import.meta.env.DEV) {
            // eslint-disable-next-line no-console
            console.warn('[root.beforeLoad] setup status check failed', error)
          }
          return null
        }),
        authBootstrap,
      ])

      if (status?.success && status.data) {
        if (!status.data.status) {
          throw redirect({ to: '/setup' })
        }
        setupStatusChecked = true
      }
    } else {
      await authBootstrap
    }
  },
  component: RootComponent,
  notFoundComponent: NotFoundError,
  errorComponent: GeneralError,
})

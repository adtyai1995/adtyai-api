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
import { useEffect, useEffectEvent, useState, type ReactNode } from 'react'

import { useAdtySite } from '@/lib/adty-site'
import { reloadDocument } from '@/lib/reload-document'
import { isPureSiteOwnerAccount, ROLE } from '@/lib/roles'
import {
  isTawkAllowedPublicPathname,
  hasTawkContextLoaded,
} from '@/lib/tawk/tawk-context'
import { TawkChatLink, TawkWidget } from '@/lib/tawk/tawk-widget'
import { isChatPaused, useAdtyUiStore } from '@/stores/adty-ui-store'
import { useAuthStore } from '@/stores/auth-store'

import { ChatActionContext } from './chat-context'
import { ChatPanel } from './chat-panel'
import { resolveChatProvider } from './config'

// Tawk runs in the document itself. Unmount the old script and navigate before
// allowing a new site or widget to run. Assigning the same URL with a hash
// would only scroll to the anchor, leaving the old script realm active.
function PublicTawk({
  identity,
  pathname,
}: {
  identity: string
  pathname: string
}) {
  const [initialIdentity] = useState(identity)
  const changed = identity !== initialIdentity
  useEffect(() => {
    if (changed) reloadDocument()
  }, [changed])
  return changed ? null : <TawkWidget pathname={pathname} />
}

const maxChatAge = 5 * 60_000

/** A background tab may wake after the deadline, before timers run. */
function useChatExpiry(
  watching: boolean,
  updatedAt: number,
  refetch: ReturnType<typeof useAdtySite>['refetch']
) {
  const expiresAt = updatedAt + maxChatAge
  const [expiredAt, setExpiredAt] = useState<number>()
  const expired = expiredAt === expiresAt
  useEffect(() => {
    // When the timer retires a frame, keep listening for recovery until a
    // successful GET replaces the expired timestamp. Never poll an idle launcher.
    if (!watching && !expired) return
    const check = () => {
      if (Date.now() < expiresAt) return
      setExpiredAt(expiresAt)
      if (!document.hidden) void refetch({ cancelRefetch: false })
    }
    let timer: number | undefined
    if (!expired) {
      const remaining = expiresAt - Date.now()
      // An idle click may have just failed after the deadline. Keep the
      // retirement through reconnect, without immediately repeating that GET.
      if (remaining <= 0) setExpiredAt(expiresAt)
      else timer = window.setTimeout(check, remaining)
    }
    window.addEventListener('focus', check)
    document.addEventListener('visibilitychange', check)
    return () => {
      window.clearTimeout(timer)
      window.removeEventListener('focus', check)
      document.removeEventListener('visibilitychange', check)
    }
  }, [watching, expired, expiresAt, refetch])
  return expired || (watching && Date.now() >= expiresAt)
}

/** Stay above the outlet: changing console routes must not reconnect a conversation. */
export function SiteChat({
  pathname,
  children,
}: {
  pathname: string
  children: ReactNode
}) {
  const siteQuery = useAdtySite()
  const site = siteQuery.data
  const onSupportPage = /^\/support\/?$/i.test(pathname)
  const user = useAuthStore((state) => state.auth.user)
  const sid = useAuthStore((state) => state.auth.session?.sid)
  const paused = useAdtyUiStore(isChatPaused)
  const sensitive =
    /^\/(otp|forgot-password|reset|user\/reset|security|setup|site-admin|site-owner|site-staff|admin-[^/]+|system-settings)(?:\/|$)/i.test(
      pathname
    )
  const publicPage = !user && isTawkAllowedPublicPathname(pathname)
  const management =
    user &&
    (user.role >= ROLE.ADMIN ||
      isPureSiteOwnerAccount(user) ||
      !!user.staff_site_id)
  const eligible = !sensitive && !management
  const configured = site && eligible ? resolveChatProvider(site) : 'off'
  const [frame, setFrame] = useState<HTMLIFrameElement | null>(null)
  const live =
    configured === 'tawk' || (configured === 'salesmartly' && !!frame)
  const offline = siteQuery.isError || siteQuery.fetchStatus === 'paused'
  const expired = useChatExpiry(
    live || (configured !== 'off' && offline),
    siteQuery.dataUpdatedAt,
    siteQuery.refetch
  )
  const provider = expired ? 'off' : configured
  const sales = provider === 'salesmartly'
  const [inlineTarget, setInlineTarget] = useState<HTMLSpanElement | null>(null)

  // The root survives client navigation. Recheck stale settings on a route
  // change without restarting an existing refresh.
  const refreshOnNavigation = useEffectEvent(() => {
    if (siteQuery.isStale) void siteQuery.refetch({ cancelRefetch: false })
  })
  useEffect(() => {
    refreshOnNavigation()
  }, [pathname])

  // An initial failure has no provider, and expiry removes the frame. Both
  // still need recovery on this page. A confirmed removal has a timestamp.
  const recovering =
    eligible &&
    (offline || expired) &&
    (configured !== 'off' || siteQuery.dataUpdatedAt === 0)
  const shouldRecheck = live || recovering
  const tawk = provider === 'tawk'
  const refetch = siteQuery.refetch
  useEffect(() => {
    if (!shouldRecheck) return
    const timer = window.setInterval(() => {
      void refetch({ cancelRefetch: false })
    }, 15_000)
    return () => window.clearInterval(timer)
  }, [shouldRecheck, refetch])

  useEffect(() => {
    if (!tawk || publicPage) return
    // Embedded Tawk owns its own pagehide/pageshow cleanup. A direct link
    // also needs a fresh login and host check after being frozen.
    function restore(event: PageTransitionEvent) {
      if (event.persisted) reloadDocument()
    }
    window.addEventListener('pageshow', restore)
    return () => window.removeEventListener('pageshow', restore)
  }, [tawk, publicPage])

  // Only a document navigation fully removes an already executed Tawk script.
  useEffect(() => {
    if (publicPage && provider === 'tawk') return
    if (hasTawkContextLoaded()) {
      reloadDocument()
    }
  }, [publicPage, provider])

  let action: 'tawk' | typeof setInlineTarget | null = null
  if (!paused && onSupportPage) {
    if (sales) action = setInlineTarget
    if (tawk) action = 'tawk'
  }
  return (
    <ChatActionContext.Provider value={action}>
      {children}
      {provider === 'tawk' &&
        (publicPage ? (
          <PublicTawk
            identity={JSON.stringify([
              site?.site_id,
              site?.tawk_property_id,
              site?.tawk_widget_id,
            ])}
            pathname={pathname}
          />
        ) : (
          !onSupportPage && <TawkChatLink />
        ))}
      {site && configured === 'salesmartly' && (
        <ChatPanel
          key={JSON.stringify([
            site.site_id,
            user?.id,
            sid,
            site.chat_origin,
            site.salesmartly_project,
          ])}
          inlineTarget={inlineTarget}
          frameRef={setFrame}
          expired={expired}
          site={site}
          signedIn={Boolean(user)}
          onSupportPage={onSupportPage}
          refreshSite={siteQuery.refetch}
          payment={paused}
        />
      )}
    </ChatActionContext.Provider>
  )
}

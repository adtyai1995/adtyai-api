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
import { MessageCircle } from 'lucide-react'
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { buttonVariants } from '@/components/ui/button'
import { cn } from '@/lib/utils'
import { useAdtySite } from '@/lib/adty-site'
import { isHomePath } from '@/lib/home-langs'
import { useAdtyUiStore } from '@/stores/adty-ui-store'
import { useAuthStore } from '@/stores/auth-store'

import {
  installTawkSettingsLocaleHook,
  officialTawkLocale,
  type OfficialTawkLocale,
} from './tawk-locale'

/** The subset of the tawk.to JavaScript API we call. */
type TawkApi = {
  onLoad?: () => void
  hideWidget?: () => void
  showWidget?: () => void
  shutdown?: () => void
}

declare global {
  interface Window {
    Tawk_API?: TawkApi
    Tawk_LoadStart?: Date
    $_Tawk?: { init?: boolean }
  }
}

const TAWK_SCRIPT_ID = 'adty-tawk-script'

// tawk.to property and widget ids are plain tokens; anything else is a typo or
// an injection attempt and must not reach the script URL.
const TAWK_ID_PATTERN = /^[A-Za-z0-9_-]{1,64}$/

const TAWK_PUBLIC_EXACT_PATHS = new Set([
  '/pricing',
  '/affiliate',
  '/partner',
  '/privacy-policy',
  '/refund-policy',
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

function hasTawkContextLoaded(loadedInWidget: boolean): boolean {
  if (loadedInWidget) return true
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return false
  }
  if (document.documentElement.dataset.adtyTawkLoaded === '1') {
    return true
  }
  if (
    document.querySelector(
      `#${TAWK_SCRIPT_ID}, script[src*="embed.tawk.to"]`
    ) !== null
  ) {
    return true
  }
  return Boolean(window.Tawk_API || window.$_Tawk)
}

function officialEmbedSrc(propertyId: string, widgetId: string): string {
  return `https://embed.tawk.to/${encodeURIComponent(propertyId)}/${encodeURIComponent(widgetId)}`
}

// The direct chat opens in its own document on sign-in and console pages.
export function TawkChatLink() {
  const site = useAdtySite()
  const { t } = useTranslation()
  const paymentOpen = useAdtyUiStore((state) => state.paymentDialogOpen)
  const property = site.data?.tawk_property_id?.trim() ?? ''
  const widget = site.data?.tawk_widget_id?.trim() ?? ''
  if (
    paymentOpen ||
    !TAWK_ID_PATTERN.test(property) ||
    !TAWK_ID_PATTERN.test(widget)
  ) {
    return null
  }

  return (
    <a
      className={cn(
        buttonVariants(),
        'fixed right-4 bottom-[max(1rem,env(safe-area-inset-bottom))] z-40 h-11 rounded-full px-4 shadow-md'
      )}
      href={`https://tawk.to/chat/${property}/${widget}`}
      target='_blank'
      rel='noopener noreferrer'
    >
      <MessageCircle aria-hidden='true' />
      {t('Support')}
    </a>
  )
}

type WrappedTawkOnLoad = (() => void) & {
  __adtyWrapped?: true
  __adtyOriginal?: () => void
}

function bindPaymentDialogOnLoad(): () => void {
  const tawk: TawkApi = window.Tawk_API ?? {}
  const currentOnLoad = tawk.onLoad as WrappedTawkOnLoad | undefined
  const originalOnLoad = currentOnLoad?.__adtyWrapped
    ? currentOnLoad.__adtyOriginal
    : currentOnLoad
  const wrappedOnLoad: WrappedTawkOnLoad = () => {
    originalOnLoad?.()
    // A payment dialog may have opened before the widget finished loading.
    if (useAdtyUiStore.getState().paymentDialogOpen) {
      window.Tawk_API?.hideWidget?.()
    }
  }
  wrappedOnLoad.__adtyWrapped = true
  wrappedOnLoad.__adtyOriginal = originalOnLoad
  tawk.onLoad = wrappedOnLoad
  window.Tawk_API = tawk
  return () => {
    if (window.Tawk_API?.onLoad === wrappedOnLoad) {
      if (originalOnLoad) {
        window.Tawk_API.onLoad = originalOnLoad
      } else {
        delete window.Tawk_API.onLoad
      }
    }
  }
}

function teardownTawkEmbed() {
  window.Tawk_API?.shutdown?.()
  document.querySelector(`#${TAWK_SCRIPT_ID}`)?.remove()
  document
    .querySelectorAll('script[src*="embed.tawk.to/_s/"]')
    .forEach((node) => node.remove())
  if (window.$_Tawk) {
    window.$_Tawk.init = undefined
  }
}

/**
 * Loads the official tawk.to embed once both ids are set in the site settings
 * (one property/widget pair) and hides it while a payment dialog is open.
 *
 * Tawk has no documented JS API to switch language on a single widget. The
 * official v4 embed applies language at load from widget-settings
 * (`changeLanguage(data.widget.language || "en")`) using pack tags `en` and
 * `zh_cn`. The settings hook maps the current official UI language onto those
 * tags, and a language switch remounts this same embed so the tag is applied
 * at load. Everything touching window runs in effects, so the landing page
 * can still be prerendered.
 */
export function TawkWidget(props: { pathname?: string } = {}) {
  const site = useAdtySite()
  const { i18n } = useTranslation()
  const isAuthenticated = useAuthStore((state) => Boolean(state.auth.user))
  // Never fall back to main-site Tawk IDs when a subsite has none configured;
  // only the IDs returned for the active site host are accepted.
  const propertyId = site.data?.tawk_property_id?.trim() ?? ''
  const widgetId = site.data?.tawk_widget_id?.trim() ?? ''
  const tawkLocale = officialTawkLocale(i18n.resolvedLanguage || i18n.language)
  const localeRef = useRef<OfficialTawkLocale>(tawkLocale)
  localeRef.current = tawkLocale
  const tawkLoadedRef = useRef(false)

  const currentPathname =
    props.pathname ??
    (typeof window !== 'undefined' ? window.location.pathname : '/')
  const canLoadOnRoute =
    !isAuthenticated && isTawkAllowedPublicPathname(currentPathname)

  const hasValidTawkIds =
    TAWK_ID_PATTERN.test(propertyId) && TAWK_ID_PATTERN.test(widgetId)
  const shouldLoadTawk = canLoadOnRoute && hasValidTawkIds

  useEffect(() => {
    if (!shouldLoadTawk) return
    return installTawkSettingsLocaleHook(() => localeRef.current)
  }, [shouldLoadTawk])

  useEffect(() => {
    if (!shouldLoadTawk) {
      teardownTawkEmbed()
      return
    }
    const src = officialEmbedSrc(propertyId, widgetId)
    const existing = document.querySelector(`#${TAWK_SCRIPT_ID}`)
    if (
      existing instanceof HTMLScriptElement &&
      existing.src === src &&
      existing.dataset.tawkLocale === tawkLocale
    ) {
      tawkLoadedRef.current = true
      document.documentElement.dataset.adtyTawkLoaded = '1'
      return
    }
    if (existing) {
      teardownTawkEmbed()
    }

    const restoreOnLoad = bindPaymentDialogOnLoad()
    window.Tawk_LoadStart = new Date()

    const script = document.createElement('script')
    script.id = TAWK_SCRIPT_ID
    script.async = true
    script.src = src
    script.charset = 'UTF-8'
    script.setAttribute('crossorigin', '*')
    script.dataset.tawkLocale = tawkLocale
    document.body.appendChild(script)
    tawkLoadedRef.current = true
    document.documentElement.dataset.adtyTawkLoaded = '1'

    return () => {
      restoreOnLoad()
      teardownTawkEmbed()
    }
  }, [shouldLoadTawk, propertyId, widgetId, tawkLocale])

  useEffect(() => {
    if (typeof window === 'undefined' || typeof document === 'undefined') {
      return
    }

    const handleDocumentClick = (event: MouseEvent) => {
      if (
        event.defaultPrevented ||
        event.button !== 0 ||
        event.metaKey ||
        event.ctrlKey ||
        event.shiftKey ||
        event.altKey
      ) {
        return
      }
      if (!hasTawkContextLoaded(tawkLoadedRef.current)) {
        return
      }
      const anchor =
        event.target instanceof Element
          ? event.target.closest('a[href]')
          : null
      if (!(anchor instanceof HTMLAnchorElement)) return
      if (anchor.hasAttribute('download')) return
      const anchorTarget = anchor.target.trim().toLowerCase()
      if (anchorTarget && anchorTarget !== '_self') return

      let targetUrl: URL
      try {
        targetUrl = new URL(anchor.href, window.location.href)
      } catch {
        return
      }
      if (targetUrl.origin !== window.location.origin) return
      if (isTawkAllowedPublicPathname(targetUrl.pathname)) return

      // Force a hard document navigation so the third-party Tawk script
      // realm is completely destroyed before entering auth or console pages.
      event.preventDefault()
      event.stopPropagation()
      teardownTawkEmbed()
      window.location.assign(targetUrl.href)
    }

    const handlePopState = () => {
      if (!hasTawkContextLoaded(tawkLoadedRef.current)) {
        return
      }
      if (isTawkAllowedPublicPathname(window.location.pathname)) {
        return
      }
      teardownTawkEmbed()
      window.location.assign(window.location.href)
    }

    document.addEventListener('click', handleDocumentClick, true)
    window.addEventListener('popstate', handlePopState)
    return () => {
      document.removeEventListener('click', handleDocumentClick, true)
      window.removeEventListener('popstate', handlePopState)
    }
  }, [])

  useEffect(
    () =>
      useAdtyUiStore.subscribe((state, previousState) => {
        if (state.paymentDialogOpen === previousState.paymentDialogOpen) return
        // Before the widget loads these are undefined; onLoad catches up.
        if (state.paymentDialogOpen) {
          window.Tawk_API?.hideWidget?.()
        } else {
          window.Tawk_API?.showWidget?.()
        }
      }),
    []
  )

  return null
}

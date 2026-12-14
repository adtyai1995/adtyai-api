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
import { LoaderCircle, MessageCircle, RefreshCw } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button, buttonVariants } from '@/components/ui/button'
import { useAdtySite } from '@/lib/adty-site'
import { isTawkId } from '@/lib/chat/config'
import { reloadDocument } from '@/lib/reload-document'
import { cn } from '@/lib/utils'
import { isChatPaused, useAdtyUiStore } from '@/stores/adty-ui-store'
import { useAuthStore } from '@/stores/auth-store'

import {
  isTawkAllowedPublicPathname,
  hasTawkContextLoaded,
  TAWK_SCRIPT_ID,
} from './tawk-context'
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

const TAWK_READY_TIMEOUT_MS = 15_000

function officialEmbedSrc(propertyId: string, widgetId: string): string {
  return `https://embed.tawk.to/${encodeURIComponent(propertyId)}/${encodeURIComponent(widgetId)}`
}

// The direct chat opens in its own document on sign-in and console pages.
export function TawkChatLink({ inline = false }: { inline?: boolean } = {}) {
  const site = useAdtySite()
  const { t } = useTranslation()
  const paymentOpen = useAdtyUiStore(isChatPaused)
  const property = site.data?.tawk_property_id?.trim() ?? ''
  const widget = site.data?.tawk_widget_id?.trim() ?? ''
  if (paymentOpen || !isTawkId(property) || !isTawkId(widget)) {
    return null
  }

  return (
    <a
      className={cn(
        buttonVariants(inline ? { variant: 'outline', size: 'sm' } : {}),
        inline
          ? 'h-8 rounded-full px-3.5'
          : 'fixed right-4 bottom-[max(1rem,env(safe-area-inset-bottom))] z-40 h-11 rounded-full px-4 shadow-md'
      )}
      href={`https://tawk.to/chat/${property}/${widget}`}
      target='_blank'
      rel='noopener noreferrer'
    >
      <MessageCircle aria-hidden='true' />
      {inline ? t('Live chat') : t('Support')}
    </a>
  )
}

type WrappedTawkOnLoad = (() => void) & {
  __adtyWrapped?: true
  __adtyOriginal?: () => void
}

function bindPaymentDialogOnLoad(onLoad?: () => void): () => void {
  const tawk: TawkApi = window.Tawk_API ?? {}
  const currentOnLoad = tawk.onLoad as WrappedTawkOnLoad | undefined
  const originalOnLoad = currentOnLoad?.__adtyWrapped
    ? currentOnLoad.__adtyOriginal
    : currentOnLoad
  const wrappedOnLoad: WrappedTawkOnLoad = () => {
    originalOnLoad?.()
    onLoad?.()
    // A payment dialog may have opened before the widget finished loading.
    if (isChatPaused(useAdtyUiStore.getState())) {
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
  const { t, i18n } = useTranslation()
  const isAuthenticated = useAuthStore((state) => Boolean(state.auth.user))
  // Never fall back to main-site Tawk IDs when a subsite has none configured;
  // only the IDs returned for the active site host are accepted.
  const propertyId = site.data?.tawk_property_id?.trim() ?? ''
  const widgetId = site.data?.tawk_widget_id?.trim() ?? ''
  const tawkLocale = officialTawkLocale(i18n.resolvedLanguage || i18n.language)
  const localeRef = useRef<OfficialTawkLocale>(tawkLocale)
  localeRef.current = tawkLocale
  const tawkLoadedRef = useRef(false)
  const [loadState, setLoadState] = useState<
    'idle' | 'loading' | 'ready' | 'failed'
  >('idle')
  const [retryCount, setRetryCount] = useState(0)
  const paymentOpen = useAdtyUiStore(isChatPaused)

  const currentPathname =
    props.pathname ??
    (typeof window !== 'undefined' ? window.location.pathname : '/')
  const canLoadOnRoute =
    !isAuthenticated && isTawkAllowedPublicPathname(currentPathname)

  const hasValidTawkIds = isTawkId(propertyId) && isTawkId(widgetId)
  const shouldLoadTawk = canLoadOnRoute && hasValidTawkIds

  useEffect(() => {
    if (!shouldLoadTawk) return
    return installTawkSettingsLocaleHook(() => localeRef.current)
  }, [shouldLoadTawk])

  useEffect(() => {
    if (!shouldLoadTawk) {
      setLoadState('idle')
      teardownTawkEmbed()
      return
    }
    let active = true
    let settled = false
    let readyTimeout: number | undefined
    const fail = () => {
      if (!active || settled) return
      settled = true
      if (readyTimeout !== undefined) window.clearTimeout(readyTimeout)
      setLoadState('failed')
    }
    const waitForReady = () => {
      // A slow SDK can still become usable. Only a script error is final.
      readyTimeout = window.setTimeout(() => {
        if (active && !settled) setLoadState('failed')
      }, TAWK_READY_TIMEOUT_MS)
    }
    setLoadState('loading')
    const src = officialEmbedSrc(propertyId, widgetId)
    if (retryCount > 0 && document.querySelector(`#${TAWK_SCRIPT_ID}`)) {
      teardownTawkEmbed()
    }
    const existing = document.querySelector(`#${TAWK_SCRIPT_ID}`)
    if (
      existing instanceof HTMLScriptElement &&
      existing.src === src &&
      existing.dataset.tawkLocale === tawkLocale
    ) {
      tawkLoadedRef.current = true
      document.documentElement.dataset.adtyTawkLoaded = '1'
      const restoreOnLoad = bindPaymentDialogOnLoad(() => {
        if (!active || settled) return
        settled = true
        if (readyTimeout !== undefined) window.clearTimeout(readyTimeout)
        existing.dataset.adtyTawkReady = 'true'
        setLoadState('ready')
      })
      const handleError = () => fail()
      existing.addEventListener('error', handleError, { once: true })
      if (existing.dataset.adtyTawkReady === 'true') {
        settled = true
        setLoadState('ready')
      } else {
        waitForReady()
      }
      return () => {
        active = false
        if (readyTimeout !== undefined) window.clearTimeout(readyTimeout)
        existing.removeEventListener('error', handleError)
        restoreOnLoad()
      }
    }
    if (existing) {
      teardownTawkEmbed()
    }

    const script = document.createElement('script')
    const restoreOnLoad = bindPaymentDialogOnLoad(() => {
      if (!active || settled) return
      settled = true
      if (readyTimeout !== undefined) window.clearTimeout(readyTimeout)
      script.dataset.adtyTawkReady = 'true'
      setLoadState('ready')
    })
    window.Tawk_LoadStart = new Date()

    script.id = TAWK_SCRIPT_ID
    script.async = true
    script.src = src
    script.charset = 'UTF-8'
    script.setAttribute('crossorigin', '*')
    script.dataset.tawkLocale = tawkLocale
    script.addEventListener('error', fail, { once: true })
    waitForReady()
    document.body.appendChild(script)
    tawkLoadedRef.current = true
    document.documentElement.dataset.adtyTawkLoaded = '1'

    return () => {
      active = false
      if (readyTimeout !== undefined) window.clearTimeout(readyTimeout)
      restoreOnLoad()
      teardownTawkEmbed()
    }
  }, [shouldLoadTawk, propertyId, widgetId, tawkLocale, retryCount])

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
        event.target instanceof Element ? event.target.closest('a[href]') : null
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
      reloadDocument()
    }

    const handlePageHide = (event: PageTransitionEvent) => {
      if (!event.persisted || !tawkLoadedRef.current) return
      window.Tawk_API?.hideWidget?.()
      teardownTawkEmbed()
    }
    const handlePageShow = (event: PageTransitionEvent) => {
      if (event.persisted && tawkLoadedRef.current) reloadDocument()
    }

    document.addEventListener('click', handleDocumentClick, true)
    window.addEventListener('pagehide', handlePageHide)
    window.addEventListener('pageshow', handlePageShow)
    window.addEventListener('popstate', handlePopState)
    return () => {
      document.removeEventListener('click', handleDocumentClick, true)
      window.removeEventListener('pagehide', handlePageHide)
      window.removeEventListener('pageshow', handlePageShow)
      window.removeEventListener('popstate', handlePopState)
    }
  }, [])

  useEffect(
    () =>
      useAdtyUiStore.subscribe((state, previousState) => {
        if (isChatPaused(state) === isChatPaused(previousState)) return
        // Before the widget loads these are undefined; onLoad catches up.
        if (isChatPaused(state)) {
          window.Tawk_API?.hideWidget?.()
        } else {
          window.Tawk_API?.showWidget?.()
        }
      }),
    []
  )

  if (!shouldLoadTawk || paymentOpen) return null
  if (loadState === 'failed') {
    return (
      <div className='bg-background text-foreground fixed right-4 bottom-[max(1rem,env(safe-area-inset-bottom))] z-40 flex max-w-[min(24rem,calc(100vw-2rem))] flex-col gap-3 rounded-xl border p-4 shadow-xl'>
        <p role='alert' className='text-sm'>
          {t('Live chat is unavailable right now.')}
        </p>
        <div className='flex flex-wrap gap-2'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => {
              setLoadState('loading')
              setRetryCount((count) => count + 1)
            }}
          >
            <RefreshCw aria-hidden='true' />
            {t('Try again')}
          </Button>
          <TawkChatLink inline />
        </div>
      </div>
    )
  }

  if (retryCount > 0 && loadState === 'loading') {
    return (
      <div className='bg-background text-foreground fixed right-4 bottom-[max(1rem,env(safe-area-inset-bottom))] z-40 flex max-w-[min(24rem,calc(100vw-2rem))] flex-col gap-2 rounded-xl border p-3 shadow-xl'>
        <div role='status' className='flex items-center gap-2 text-sm'>
          <LoaderCircle
            className='size-4 motion-safe:animate-spin'
            aria-hidden='true'
          />
          {t('Connecting to support…')}
        </div>
        <TawkChatLink inline />
      </div>
    )
  }

  return null
}

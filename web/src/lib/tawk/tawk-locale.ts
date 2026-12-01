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
import { normalizeInterfaceLanguage } from '@/i18n/languages'

/**
 * Locale tags used by the official tawk.to v4 widget language packs
 * (`https://embed.tawk.to/_s/v4/app/<build>/languages/{{lng}}.json`).
 * Simplified Chinese is `zh_cn`, not `zh-CN`. English is `en`.
 * Unofficial packs such as `zh_tw` exist on Tawk's CDN but are not
 * official ADTY product languages and must not be selected.
 */
export const TAWK_LOCALE_EN = 'en'
export const TAWK_LOCALE_ZH_CN = 'zh_cn'

export type OfficialTawkLocale =
  | typeof TAWK_LOCALE_EN
  | typeof TAWK_LOCALE_ZH_CN

const TAWK_WIDGET_SETTINGS_HOST = 'va.tawk.to'
const TAWK_WIDGET_SETTINGS_PATH_PREFIX = '/v1/widget-settings'

export function officialTawkLocale(
  language?: string | null
): OfficialTawkLocale {
  return normalizeInterfaceLanguage(language) === 'zhCN'
    ? TAWK_LOCALE_ZH_CN
    : TAWK_LOCALE_EN
}

export function isTawkWidgetSettingsUrl(value: unknown): boolean {
  const url = tawkRequestUrl(value)
  if (!url || !url.includes(TAWK_WIDGET_SETTINGS_HOST)) return false
  try {
    const base =
      typeof window !== 'undefined' &&
      window.location?.origin &&
      window.location.origin !== 'null'
        ? window.location.origin
        : 'https://invalid.local'
    const parsed = new URL(url, base)
    return (
      parsed.protocol === 'https:' &&
      parsed.hostname === TAWK_WIDGET_SETTINGS_HOST &&
      parsed.pathname.startsWith(TAWK_WIDGET_SETTINGS_PATH_PREFIX)
    )
  } catch {
    return false
  }
}

export function rewriteTawkWidgetSettings(
  payload: unknown,
  locale: OfficialTawkLocale
): unknown {
  if (!payload || typeof payload !== 'object') return payload
  const root = payload as { data?: { widget?: Record<string, unknown> } }
  if (!root.data || typeof root.data !== 'object') return payload
  const widget = root.data.widget
  if (!widget || typeof widget !== 'object') return payload
  return {
    ...root,
    data: {
      ...root.data,
      widget: { ...widget, language: locale },
    },
  }
}

type LocaleGetter = () => OfficialTawkLocale

type InstalledFetchPatch = {
  original: typeof window.fetch
  wrapped: typeof window.fetch
}

type InstalledXhrPatch = {
  originalOpen: typeof XMLHttpRequest.prototype.open
  originalSend: typeof XMLHttpRequest.prototype.send
  wrappedOpen: typeof XMLHttpRequest.prototype.open
  wrappedSend: typeof XMLHttpRequest.prototype.send
}

const activeLocaleGetters: LocaleGetter[] = []
let installedFetchPatch: InstalledFetchPatch | null = null
let installedXhrPatch: InstalledXhrPatch | null = null

function currentActiveLocale(): OfficialTawkLocale | null {
  const getter = activeLocaleGetters.at(-1)
  return getter ? getter() : null
}

function ensureFetchPatchInstalled(): void {
  if (installedFetchPatch) return
  const original = window.fetch
  if (typeof original !== 'function') return
  const wrapped: typeof window.fetch = async (input, init) => {
    const locale = currentActiveLocale()
    if (!locale || !isTawkWidgetSettingsUrl(input)) {
      return original.call(window, input, init)
    }
    const response = await original.call(window, input, init)
    if (!response.ok) {
      return response
    }
    try {
      const rewritten = rewriteTawkWidgetSettings(
        await response.clone().json(),
        locale
      )
      return new Response(JSON.stringify(rewritten), {
        status: response.status,
        statusText: response.statusText,
        headers: response.headers,
      })
    } catch {
      return response
    }
  }
  window.fetch = wrapped
  installedFetchPatch = { original, wrapped }
}

function restoreFetchPatchIfUnused(): void {
  if (!installedFetchPatch || activeLocaleGetters.length > 0) return
  const { original, wrapped } = installedFetchPatch
  installedFetchPatch = null
  if (window.fetch === wrapped) {
    window.fetch = original
  }
}

function ensureXhrPatchInstalled(): void {
  if (installedXhrPatch || typeof XMLHttpRequest === 'undefined') return
  const proto = XMLHttpRequest.prototype
  const originalOpen = proto.open
  const originalSend = proto.send
  const wrappedOpen: typeof proto.open = function (
    this: XMLHttpRequest,
    method: string,
    url: string | URL,
    async?: boolean,
    username?: string | null,
    password?: string | null
  ) {
    const isTarget =
      activeLocaleGetters.length > 0 && isTawkWidgetSettingsUrl(url)
    ;(
      this as XMLHttpRequest & { __adtyTawkSettings?: boolean }
    ).__adtyTawkSettings = isTarget
    return originalOpen.call(
      this,
      method,
      url,
      async ?? true,
      username,
      password
    )
  }
  const wrappedSend: typeof proto.send = function (
    this: XMLHttpRequest,
    body?: Document | XMLHttpRequestBodyInit | null
  ) {
    if (
      (this as XMLHttpRequest & { __adtyTawkSettings?: boolean })
        .__adtyTawkSettings
    ) {
      this.addEventListener(
        'readystatechange',
        function () {
          if (
            this.readyState !== 4 ||
            this.status < 200 ||
            this.status >= 300
          ) {
            return
          }
          const locale = currentActiveLocale()
          if (!locale) return
          try {
            const rewritten = rewriteTawkWidgetSettings(
              JSON.parse(this.responseText),
              locale
            )
            const text = JSON.stringify(rewritten)
            Object.defineProperty(this, 'responseText', {
              configurable: true,
              get: () => text,
            })
            Object.defineProperty(this, 'response', {
              configurable: true,
              get: () => text,
            })
          } catch {
            // Leave the original body if it is not JSON settings.
          }
        },
        true
      )
    }
    return originalSend.call(this, body)
  }
  proto.open = wrappedOpen
  proto.send = wrappedSend
  installedXhrPatch = {
    originalOpen,
    originalSend,
    wrappedOpen,
    wrappedSend,
  }
}

function restoreXhrPatchIfUnused(): void {
  if (!installedXhrPatch || activeLocaleGetters.length > 0) return
  const { originalOpen, originalSend, wrappedOpen, wrappedSend } =
    installedXhrPatch
  installedXhrPatch = null
  const proto = XMLHttpRequest.prototype
  if (proto.open === wrappedOpen) {
    proto.open = originalOpen
  }
  if (proto.send === wrappedSend) {
    proto.send = originalSend
  }
}

/**
 * Tawk v4 applies the widget language at load from
 * `GET https://va.tawk.to/v1/widget-settings` via
 * `changeLanguage(data.widget.language || "en")`. There is no documented
 * JS API to set language on a single property/widget pair. This hook
 * rewrites that official field to the current official product language
 * so the same site-setting IDs follow zh-CN / en.
 */
export function installTawkSettingsLocaleHook(
  getLocale: LocaleGetter
): () => void {
  activeLocaleGetters.push(getLocale)
  ensureFetchPatchInstalled()
  ensureXhrPatchInstalled()
  let restored = false
  return () => {
    if (restored) return
    restored = true
    const idx = activeLocaleGetters.lastIndexOf(getLocale)
    if (idx !== -1) {
      activeLocaleGetters.splice(idx, 1)
    }
    restoreFetchPatchIfUnused()
    restoreXhrPatchIfUnused()
  }
}

function tawkRequestUrl(value: unknown): string {
  if (typeof value === 'string') return value
  if (value instanceof URL) return value.href
  if (value && typeof value === 'object' && 'url' in value) {
    return String((value as Request).url)
  }
  return ''
}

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

import { computed, ref, type Ref } from 'vue'

/**
 * Lightweight VitePress site-status & brand chrome helper.
 *
 * All HTML pages, markdown page chunks, and local search indexes are rewritten
 * server-side per site by router/adty_docs.go (with partner routes and assets
 * strictly blocked for subsites). This module reads the server-injected initial
 * snapshot (`window.__ADTY_DOCS_SITE__`), hydrates live payment methods and
 * referral rules from same-origin `GET /api/status`, and updates lightweight
 * chrome (favicon, navbar logo, and feature-gated nav classes).
 */
export interface PublicReferralInfo {
  enabled: boolean
  defaultRatePercent: string
  observationDays: number
  minWithdrawUSD: string
  usdtWithdrawFeeUSD: string
  withdrawMethods: string[]
  withdrawUSDTNetworks: string[]
}

export interface SiteBrand {
  loaded: boolean
  loadFailed: boolean
  name: string
  apiBase: string
  siteUrl: string
  logo: string
  favicon: string
  isWhiteLabel: boolean
  isSubsite: boolean
  isMainSite: boolean
  paymentMethods: string[]
  referral: PublicReferralInfo
}

interface ServerInjectedSite {
  isSubsite?: boolean
  isMainSite?: boolean
  name?: string
  apiBase?: string
  siteUrl?: string
  logo?: string
  favicon?: string
}

declare global {
  interface Window {
    __ADTY_DOCS_SITE__?: ServerInjectedSite
  }
}

export const DEFAULT_REFERRAL: PublicReferralInfo = {
  enabled: true,
  defaultRatePercent: '',
  observationDays: 0,
  minWithdrawUSD: '',
  usdtWithdrawFeeUSD: '',
  withdrawMethods: [],
  withdrawUSDTNetworks: [],
}

export const SUBSITE_API_BASE_PLACEHOLDER = 'https://YOUR_API_DOMAIN'

export const DEFAULT_BRAND: SiteBrand = {
  loaded: false,
  loadFailed: false,
  name: 'API Docs',
  apiBase: SUBSITE_API_BASE_PLACEHOLDER,
  siteUrl: '',
  logo: '',
  favicon: '',
  isWhiteLabel: true,
  isSubsite: false,
  isMainSite: false,
  paymentMethods: [],
  referral: { ...DEFAULT_REFERRAL },
}

const CONTROL_CHAR_RE = /[\u0000-\u001F\u007F]/

function normalizeOrigin(raw: string): string {
  return raw.trim().replace(/\/+$/, '')
}

export function isSafeHttpOrigin(raw: string): boolean {
  if (typeof raw !== 'string' || CONTROL_CHAR_RE.test(raw)) return false
  const value = raw.trim()
  if (!value || !/^https?:\/\//i.test(value)) return false
  try {
    const parsed = new URL(value)
    return (
      (parsed.protocol === 'http:' || parsed.protocol === 'https:') &&
      parsed.hostname.length > 0
    )
  } catch {
    return false
  }
}

export function isSafeAssetUrl(raw: string): boolean {
  if (typeof raw !== 'string' || CONTROL_CHAR_RE.test(raw)) return false
  const value = raw.trim()
  if (!value) return false
  if (value.startsWith('/')) {
    if (value.startsWith('//') || value.startsWith('/\\')) return false
    try {
      const parsed = new URL(value, 'https://example.invalid')
      return parsed.origin === 'https://example.invalid'
    } catch {
      return false
    }
  }
  return isSafeHttpOrigin(value)
}

function toStringArray(raw: unknown): string[] {
  if (!Array.isArray(raw)) return []
  return raw
    .map((item) => String(item || '').trim())
    .filter((item) => item.length > 0)
}

function parseReferralInfo(data: Record<string, unknown>): PublicReferralInfo {
  const raw = data.adty_referral_public
  if (raw && typeof raw === 'object') {
    const obj = raw as Record<string, unknown>
    return {
      enabled: Boolean(obj.enabled),
      defaultRatePercent: String(obj.default_rate_percent ?? '').trim(),
      observationDays: Math.max(0, Number(obj.observation_days ?? 0) || 0),
      minWithdrawUSD: String(obj.min_withdraw_usd ?? '').trim(),
      usdtWithdrawFeeUSD: String(obj.usdt_withdraw_fee_usd ?? '').trim(),
      withdrawMethods: toStringArray(obj.withdraw_methods),
      withdrawUSDTNetworks: toStringArray(obj.withdraw_usdt_networks),
    }
  }
  return {
    ...DEFAULT_REFERRAL,
    enabled: Boolean(data.adty_referral_enabled),
  }
}

function createInitialBrand(): SiteBrand {
  if (typeof window === 'undefined') {
    return { ...DEFAULT_BRAND, referral: { ...DEFAULT_REFERRAL } }
  }
  const injected = window.__ADTY_DOCS_SITE__
  const rawOrigin = String(window.location.origin || '')
  const fallbackSiteUrl = isSafeHttpOrigin(rawOrigin)
    ? normalizeOrigin(rawOrigin)
    : ''
  if (injected && typeof injected === 'object') {
    const isSubsite = Boolean(injected.isSubsite)
    const isMainSite = !isSubsite && Boolean(injected.isMainSite)
    const name = String(injected.name || '').trim() || DEFAULT_BRAND.name
    const rawApiBase = String(injected.apiBase || '')
    const apiBase = isSafeHttpOrigin(rawApiBase)
      ? normalizeOrigin(rawApiBase)
      : SUBSITE_API_BASE_PLACEHOLDER
    const rawSiteUrl = String(injected.siteUrl || '')
    const siteUrl = isSafeHttpOrigin(rawSiteUrl)
      ? normalizeOrigin(rawSiteUrl)
      : fallbackSiteUrl
    const rawLogo = String(injected.logo || '')
    const rawFavicon = String(injected.favicon || '')
    return {
      ...DEFAULT_BRAND,
      loaded: false,
      loadFailed: false,
      name,
      apiBase,
      siteUrl,
      logo: isSafeAssetUrl(rawLogo) ? rawLogo.trim() : '',
      favicon: isSafeAssetUrl(rawFavicon) ? rawFavicon.trim() : '',
      isWhiteLabel: true,
      isSubsite,
      isMainSite,
      referral: { ...DEFAULT_REFERRAL, enabled: !isSubsite },
    }
  }
  return {
    ...DEFAULT_BRAND,
    siteUrl: fallbackSiteUrl,
    isSubsite: false,
    isMainSite: false,
    referral: { ...DEFAULT_REFERRAL },
  }
}

const brandState = ref<SiteBrand>(createInitialBrand())
let inflightPromise: Promise<SiteBrand> | null = null

export function useSiteBrand(): Ref<SiteBrand> {
  return brandState
}

export const brandReady = computed(() => brandState.value.loaded)

export async function resolveSiteBrand(): Promise<SiteBrand> {
  if (typeof window === 'undefined') {
    return brandState.value
  }
  if (inflightPromise) {
    return inflightPromise
  }

  const pending = (async (): Promise<SiteBrand> => {
    const fail = (): SiteBrand => {
      if (inflightPromise === pending) {
        inflightPromise = null
      }
      const prev = brandState.value
      const next: SiteBrand = {
        ...prev,
        loaded: false,
        loadFailed: true,
        isMainSite: false,
        referral: { ...DEFAULT_REFERRAL, enabled: false },
      }
      brandState.value = next
      return next
    }

    try {
      const resp = await fetch('/api/status', {
        method: 'GET',
        credentials: 'omit',
        cache: 'no-store',
        headers: { Accept: 'application/json' },
      })
      if (!resp.ok) {
        return fail()
      }
      const json = (await resp.json()) as { data?: Record<string, unknown> }
      const data = json?.data
      if (!data || typeof data !== 'object') {
        return fail()
      }

      const prev = brandState.value
      const isSubsite = Boolean(
        data.adty_site && typeof data.adty_site === 'object'
      )
      const name =
        String(data.system_name || '').trim() || prev.name || DEFAULT_BRAND.name
      const rawApiBase = String(data.server_address || '')
      const apiBase = isSafeHttpOrigin(rawApiBase)
        ? normalizeOrigin(rawApiBase)
        : prev.apiBase || SUBSITE_API_BASE_PLACEHOLDER
      const rawSiteUrl = String(window.location.origin || '')
      const siteUrl = isSafeHttpOrigin(rawSiteUrl)
        ? normalizeOrigin(rawSiteUrl)
        : prev.siteUrl
      const rawLogo = String(data.logo || '')
      const logo = isSafeAssetUrl(rawLogo) ? rawLogo.trim() : prev.logo
      const rawFavicon = String(data.favicon || '')
      const favicon = isSafeAssetUrl(rawFavicon)
        ? rawFavicon.trim()
        : prev.favicon
      const paymentMethods = toStringArray(data.payment_methods)
      const referral = parseReferralInfo(data)

      const brand: SiteBrand = {
        loaded: true,
        loadFailed: false,
        name,
        apiBase,
        siteUrl,
        logo,
        favicon,
        isWhiteLabel: true,
        isSubsite,
        isMainSite: !isSubsite,
        paymentMethods,
        referral,
      }
      brandState.value = brand
      return brand
    } catch {
      return fail()
    }
  })()

  inflightPromise = pending
  return pending
}

function toggleNavVisibility(pathNeedle: string, hidden: boolean): void {
  document
    .querySelectorAll<HTMLAnchorElement>(
      `nav a[href*="${pathNeedle}"], aside a[href*="${pathNeedle}"], .VPNav a[href*="${pathNeedle}"], .VPSidebar a[href*="${pathNeedle}"], .VPDocFooter a[href*="${pathNeedle}"]`
    )
    .forEach((anchor) => {
      const container =
        anchor.closest<HTMLElement>('.VPSidebarItem') ||
        anchor.closest<HTMLElement>('.VPNavScreenMenuLink') ||
        anchor.closest<HTMLElement>('.VPNavBarMenuLink') ||
        anchor.closest<HTMLElement>('.pager') ||
        anchor
      container.style.display = hidden ? 'none' : ''
    })
}

export function applyBrandChrome(brand: SiteBrand): void {
  if (typeof document === 'undefined') return

  const hidePartner = brand.isSubsite || (brand.loaded && !brand.isMainSite)
  const hideReferral = brand.loaded && !brand.referral.enabled
  const root = document.documentElement
  root.classList.toggle('adty-is-subsite', brand.isSubsite)
  root.classList.toggle('adty-referral-disabled', hideReferral)

  toggleNavVisibility('/guides/partner', hidePartner)
  toggleNavVisibility('/guides/referral', hideReferral)

  if (brand.favicon && isSafeAssetUrl(brand.favicon)) {
    const safeFavicon = brand.favicon.trim()
    let iconLink = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
    if (!iconLink) {
      iconLink = document.createElement('link')
      iconLink.rel = 'icon'
      document.head.appendChild(iconLink)
    }
    if (iconLink.getAttribute('href') !== safeFavicon) {
      iconLink.href = safeFavicon
    }
  }

  if (brand.logo && isSafeAssetUrl(brand.logo)) {
    const safeLogo = brand.logo.trim()
    const titleEl = document.querySelector<HTMLElement>('.VPNavBarTitle .title')
    if (titleEl) {
      let img = titleEl.querySelector<HTMLImageElement>('img.adty-wl-logo')
      if (!img) {
        img = document.createElement('img')
        img.className = 'adty-wl-logo'
        img.style.height = '24px'
        img.style.width = 'auto'
        img.style.marginRight = '8px'
        img.style.borderRadius = '4px'
        titleEl.prepend(img)
      }
      if (img.getAttribute('src') !== safeLogo) {
        img.src = safeLogo
      }
      if (img.alt !== brand.name) {
        img.alt = brand.name
      }
    }
  }
}

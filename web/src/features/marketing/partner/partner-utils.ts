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
import { getCookie, setCookie } from '@/lib/cookies'
import { formatUsdUnits, parseUsdUnits } from '@/lib/money-bigint'

export const PARTNER_EMAIL_CODE_COUNTDOWN = 60
export const PARTNER_OWNER_EMAIL_MAX_LENGTH = 50
export const PARTNER_OWNER_DISPLAY_NAME_MAX_LENGTH = 20

const DEVICE_COOKIE_NAME = 'adty_did'
const DEVICE_COOKIE_MAX_AGE = 31536000
const SIMPLE_EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/
const SUBDOMAIN_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/

export interface TelegramContact {
  href: string
  display: string
  copyValue: string
}

export function readInitialPartnerRef(): string {
  if (typeof window === 'undefined') return ''
  return new URLSearchParams(window.location.search).get('ref')?.trim() ?? ''
}

export function readOrCreatePartnerDeviceHash(): string {
  const existing = getCookie(DEVICE_COOKIE_NAME)?.trim()
  if (existing) return existing
  if (
    typeof crypto === 'undefined' ||
    typeof crypto.randomUUID !== 'function'
  ) {
    return ''
  }
  const generated = crypto.randomUUID().replaceAll('-', '')
  setCookie(DEVICE_COOKIE_NAME, generated, DEVICE_COOKIE_MAX_AGE)
  return generated
}

export function formatRatePercent(rate: number | string): string {
  let raw: string
  if (typeof rate === 'number') {
    raw = Number.isFinite(rate) && rate >= 0 ? rate.toFixed(6) : ''
  } else {
    raw = rate.trim()
  }
  const units = parseUsdUnits(raw, {
    allowNegative: false,
    overflow: 'truncate',
  })
  if (units === null) return '0'
  const rounded6 = ((units + 50n) / 100n) * 100n
  return formatUsdUnits(rounded6)
}

export function formatCostFactor(factor: string | null | undefined): string {
  if (!factor) return '—'
  const units = parseUsdUnits(factor, {
    allowNegative: false,
    overflow: 'truncate',
  })
  if (units === null || units <= 0n) return '—'
  const rounded6 = ((units + 50n) / 100n) * 100n
  return formatUsdUnits(rounded6)
}

export function isValidOwnerUsername(raw: string): boolean {
  const trimmed = raw.trim()
  if (trimmed.length < 3 || trimmed.length > 20) return false
  if (trimmed.includes('@')) return false
  for (let i = 0; i < trimmed.length; i += 1) {
    const code = trimmed.charCodeAt(i)
    if (code < 0x20 || code === 0x7f) return false
  }
  return true
}

export function isValidOwnerPassword(password: string): boolean {
  const length = [...password].length
  return length >= 8 && length <= 128
}

export function isValidOwnerEmail(raw: string): boolean {
  const trimmed = raw.trim()
  if (trimmed.length === 0 || trimmed.length > PARTNER_OWNER_EMAIL_MAX_LENGTH) {
    return false
  }
  return SIMPLE_EMAIL_RE.test(trimmed)
}

export function isValidOwnerDisplayName(raw: string): boolean {
  const trimmed = raw.trim()
  return [...trimmed].length <= PARTNER_OWNER_DISPLAY_NAME_MAX_LENGTH
}

export function isValidOptionalSubdomain(raw: string): boolean {
  const trimmed = raw.trim().toLowerCase()
  if (trimmed === '') return true
  return SUBDOMAIN_RE.test(trimmed)
}

export function resolveTelegramContact(raw: string): TelegramContact | null {
  const trimmed = raw.trim()
  if (!trimmed) return null

  if (/^https?:\/\//i.test(trimmed)) {
    try {
      const parsed = new URL(trimmed)
      if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
        return null
      }
      const host = parsed.hostname.toLowerCase()
      const pathSegments = parsed.pathname.split('/').filter(Boolean)
      const isTelegramHost =
        host === 't.me' || host === 'telegram.me' || host === 'telegram.dog'
      const singleHandle =
        isTelegramHost &&
        pathSegments.length === 1 &&
        !pathSegments[0].startsWith('+')
          ? `@${pathSegments[0].replace(/^@+/, '')}`
          : ''
      const href = parsed.toString()
      return {
        href,
        display: singleHandle || href,
        copyValue: singleHandle || href,
      }
    } catch {
      return null
    }
  }

  if (/^(?:t\.me|telegram\.me|telegram\.dog)\//i.test(trimmed)) {
    const href = `https://${trimmed}`
    return resolveTelegramContact(href)
  }

  const handle = trimmed.replace(/^@+/, '')
  if (!handle) return null
  return {
    href: `https://t.me/${encodeURIComponent(handle)}`,
    display: `@${handle}`,
    copyValue: `@${handle}`,
  }
}

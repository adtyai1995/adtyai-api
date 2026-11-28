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

const REFERRAL_ASSET_PREFIX = '/api/referral-assets/'

function hasDisallowedControlOrSpace(value: string): boolean {
  for (const ch of value) {
    const code = ch.codePointAt(0) ?? 0
    if (code <= 0x20 || (code >= 0x7f && code <= 0x9f) || /\s/.test(ch)) {
      return true
    }
  }
  return false
}

/**
 * Allows only `/api/referral-assets/...` relative paths or standard `http(s):`
 * URLs, rejecting backslashes (`\\`), protocol-relative URLs (`//`), path
 * traversal (`..`), and non-HTTP(S) schemes.
 */
export function isSafeAssetOrHttpUrl(
  raw: string | null | undefined
): raw is string {
  if (typeof raw !== 'string') return false
  const value = raw.trim()
  if (!value || hasDisallowedControlOrSpace(value)) {
    return false
  }
  if (value.includes('\\') || value.startsWith('//')) {
    return false
  }
  if (value.startsWith(REFERRAL_ASSET_PREFIX)) {
    if (value.length <= REFERRAL_ASSET_PREFIX.length) return false
    const pathOnly = value.split(/[?#]/, 1)[0] ?? ''
    if (pathOnly.split('/').some((segment) => segment === '..')) {
      return false
    }
    try {
      const decoded = decodeURIComponent(pathOnly)
      if (
        decoded.includes('\\') ||
        decoded.split('/').some((segment) => segment === '..')
      ) {
        return false
      }
    } catch {
      return false
    }
    return true
  }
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

export function toSafeAssetOrHttpUrl(
  raw: string | null | undefined
): string | null {
  if (!isSafeAssetOrHttpUrl(raw)) return null
  return raw.trim()
}

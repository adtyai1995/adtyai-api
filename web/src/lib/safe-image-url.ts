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

const SAFE_DATA_IMAGE_RE =
  /^data:image\/(?:png|jpeg|jpg|webp|gif|avif|bmp|x-icon);base64,[A-Za-z0-9+/=]+$/i

function hasControlOrWhitespace(value: string): boolean {
  for (const ch of value) {
    const code = ch.codePointAt(0) ?? 0
    if (code <= 0x20 || (code >= 0x7f && code <= 0x9f) || /\s/.test(ch)) {
      return true
    }
  }
  return false
}

function isSafeRelativeApiPath(value: string): boolean {
  if (!value.startsWith('/api/') || value.length <= '/api/'.length) {
    return false
  }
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

/**
 * Validates that an image preview URL uses an allowed scheme or same-origin
 * `/api/` relative path: `http:`, `https:`, `blob:`, raster `data:image/`
 * (excluding SVG), or `/api/...` without path traversal.
 * Rejects `javascript:`, protocol-relative `//`, backslashes, and control chars.
 */
export function isSafeImagePreviewUrl(
  raw: string | null | undefined
): raw is string {
  if (typeof raw !== 'string') return false
  const value = raw.trim()
  if (!value || hasControlOrWhitespace(value)) return false
  if (value.includes('\\') || value.startsWith('//')) return false

  if (value.startsWith('/')) {
    return isSafeRelativeApiPath(value)
  }

  if (value.toLowerCase().startsWith('data:')) {
    return SAFE_DATA_IMAGE_RE.test(value)
  }

  if (value.toLowerCase().startsWith('blob:')) {
    return value.length > 'blob:'.length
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

export function toSafeImagePreviewUrl(
  raw: string | null | undefined
): string | null {
  if (!isSafeImagePreviewUrl(raw)) return null
  return raw.trim()
}

/** True when the safe preview URL can also be opened in a new browser tab (`http:`, `https:`, or `/api/`). */
export function isSafeExternalImageLink(
  raw: string | null | undefined
): boolean {
  const safe = toSafeImagePreviewUrl(raw)
  if (!safe) return false
  const lower = safe.toLowerCase()
  return (
    safe.startsWith('/api/') ||
    lower.startsWith('http://') ||
    lower.startsWith('https://')
  )
}

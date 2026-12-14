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
import { isHomePath } from '@/lib/home-langs'

export const TAWK_SCRIPT_ID = 'adty-tawk-script'

const TAWK_PUBLIC_EXACT_PATHS = new Set([
  '/pricing',
  '/affiliate',
  '/partner',
  '/privacy-policy',
  '/user-agreement',
  '/docs',
])

const TAWK_PUBLIC_PATH_PREFIXES = ['/pricing/', '/docs/']

export function isTawkAllowedPublicPathname(pathname: string): boolean {
  const normalized = (pathname.replace(/\/+$/, '') || '/').toLowerCase()
  if (isHomePath(normalized)) return true
  if (TAWK_PUBLIC_EXACT_PATHS.has(normalized)) return true
  return TAWK_PUBLIC_PATH_PREFIXES.some((prefix) =>
    normalized.startsWith(prefix)
  )
}

export function hasTawkContextLoaded(loadedInWidget = false): boolean {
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

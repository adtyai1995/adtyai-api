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
import { useNavigate, useRouterState } from '@tanstack/react-router'
import i18next from 'i18next'
import { useCallback } from 'react'

import { normalizeInterfaceLanguage } from '@/i18n/languages'

import {
  findHomeLangBySegment,
  HOME_LANG_STORAGE_KEY,
  homePathFor,
  isHomePath,
  officialHomeLangFor,
  type HomeLang,
} from './home-langs'

/** Official interface language picked by the user, or null when never picked. */
export function readHomeLang(): string | null {
  if (typeof window === 'undefined') return null
  try {
    const value = window.localStorage.getItem(HOME_LANG_STORAGE_KEY)
    if (!value) return null
    // Leftover unofficial values (zhTW, fr, …) resolve to an official language.
    return officialHomeLangFor(value).interfaceLang
  } catch {
    return null
  }
}

export function rememberHomeLang(interfaceLang: string): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(
      HOME_LANG_STORAGE_KEY,
      officialHomeLangFor(interfaceLang).interfaceLang
    )
  } catch {
    // Private mode: the choice simply is not remembered.
  }
}

export function clearHomeLang(): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.removeItem(HOME_LANG_STORAGE_KEY)
  } catch {
    // Private mode: storage unavailable.
  }
}

/**
 * Where `/` sends a visitor (adty task 9.3): the remembered home language,
 * else the interface language of a signed-in user, unless it is English.
 * Null keeps the visitor on `/`, which is English for search engines and
 * first-time visitors.
 */
export function resolveRootHomePath(options: {
  remembered: string | null
  signedIn: boolean
  interfaceLang: string
}): string | null {
  const lang =
    options.remembered ?? (options.signedIn ? options.interfaceLang : 'en')
  const path = homePathFor(normalizeInterfaceLanguage(lang))
  return path === '/' ? null : path
}

/** beforeLoad of `/`: the redirect pathname, or null to keep the root URL. */
export async function prepareRootHome(
  signedIn: boolean
): Promise<string | null> {
  const target = resolveRootHomePath({
    remembered: readHomeLang(),
    signedIn,
    interfaceLang: i18next.resolvedLanguage || i18next.language,
  })
  if (target) return target
  if (normalizeInterfaceLanguage(i18next.language) !== 'en') {
    await i18next.changeLanguage('en')
  }
  return null
}

/** Use and remember the interface language of a supported home URL. */
export async function prepareLangHome(
  segment: string
): Promise<HomeLang | undefined> {
  const lang = findHomeLangBySegment(segment)
  if (!lang) return undefined
  if (i18next.language !== lang.interfaceLang) {
    await i18next.changeLanguage(lang.interfaceLang)
  }
  rememberHomeLang(lang.interfaceLang)
  return lang
}

/**
 * Called by the language switcher after a switch: always remembers the chosen
 * language so returning to `/` keeps it, and on a home page also moves to the
 * home URL of the new language.
 */
export function useAdtyAfterLanguageChange(): (code: string) => void {
  const navigate = useNavigate()
  const location = useRouterState({ select: (state) => state.location })
  return useCallback(
    (code: string) => {
      rememberHomeLang(code)
      if (!isHomePath(location.pathname)) return
      const target = homePathFor(code)
      const current = location.pathname.replace(/\/+$/, '') || '/'
      if (target === current) return
      void navigate({ href: target + location.searchStr })
    },
    [location.pathname, location.searchStr, navigate]
  )
}

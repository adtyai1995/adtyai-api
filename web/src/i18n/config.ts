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
import i18n from 'i18next'
import { initReactI18next } from 'react-i18next'

import {
  findHomeLangBySegment,
  HOME_LANG_STORAGE_KEY,
  officialHomeLangFor,
} from '@/lib/home-langs'
import { hasSessionHint } from '@/lib/session-hint'

import { bindDocumentLang } from './adty-document-lang'
import {
  createI18nOptions,
  installInterfaceLanguageNormalization,
  toInterfaceLanguage,
} from './init-options'
import { normalizeInterfaceLanguage } from './languages'

// The product ships two interface languages only: Simplified Chinese and
// English (conventions E / A.20.1). Leftover packs on disk are never loaded.
// Simplified Chinese is split into the lightweight public core (`zh.json`)
// and an on-demand console pack (`zh-console.json`) loaded for authenticated
// console routes so unauthenticated visitors never download admin copy.
const localeLoaders = {
  en: () => import('./locales/en.json'),
  zhCN: () => import('./locales/zh.json'),
} as const

let consoleZhLoaded = false
let consoleZhLoadPromise: Promise<void> | null = null
let consolePackRequested = false

const PUBLIC_PATH_EXACT = new Set([
  '',
  '/',
  '/sign-in',
  '/sign-up',
  '/register',
  '/forgot-password',
  '/reset',
  '/user/reset',
  '/otp',
  '/partner',
  '/affiliate',
  '/user-agreement',
  '/privacy-policy',
  '/refund-policy',
  '/401',
  '/403',
  '/404',
  '/500',
  '/503',
])

const PUBLIC_PATH_PREFIXES = [
  '/pricing',
  '/docs',
  '/r/',
  '/team-register/',
]

function isPublicPathname(pathname: string): boolean {
  const normalized = pathname.replace(/\/+$/, '') || '/'
  if (PUBLIC_PATH_EXACT.has(normalized)) return true
  if (findHomeLangBySegment(normalized.slice(1))) return true
  return PUBLIC_PATH_PREFIXES.some(
    (prefix) =>
      normalized === prefix.replace(/\/$/, '') || normalized.startsWith(prefix)
  )
}

function shouldLoadConsolePack(): boolean {
  if (consolePackRequested) return true
  if (typeof window === 'undefined') return false
  if (hasSessionHint()) return true
  return !isPublicPathname(window.location.pathname)
}

/**
 * Load the console Simplified Chinese resource bundle on demand and merge it
 * into the `zhCN` translation namespace. Safe to call repeatedly; failed loads
 * clear the cached promise so subsequent navigations recover cleanly.
 */
export async function loadConsoleLanguagePack(
  language?: string
): Promise<void> {
  consolePackRequested = true
  const code = toInterfaceLanguage(
    language ?? i18n.resolvedLanguage ?? i18n.language
  )
  if (code !== 'zhCN' || consoleZhLoaded) return
  if (!consoleZhLoadPromise) {
    consoleZhLoadPromise = import('./locales/zh-console.json')
      .then((pack) => {
        const messages = pack.default as { translation?: object }
        i18n.addResourceBundle(
          'zhCN',
          'translation',
          messages.translation ?? pack.default,
          true,
          true
        )
        consoleZhLoaded = true
      })
      .catch((error) => {
        consoleZhLoadPromise = null
        throw error
      })
  }
  await consoleZhLoadPromise
}

/** Load one language pack. The other languages stay out of the first page load. */
export async function loadInterfaceLanguage(
  value: string | undefined
): Promise<void> {
  const code = toInterfaceLanguage(value)
  const needsConsole = code === 'zhCN' && shouldLoadConsolePack()

  const tasks: Promise<void>[] = []
  if (!i18n.hasResourceBundle(code, 'translation')) {
    tasks.push(
      localeLoaders[code]().then((pack) => {
        const messages = pack.default as { translation?: object }
        i18n.addResourceBundle(
          code,
          'translation',
          messages.translation ?? pack.default,
          true,
          true
        )
      })
    )
  }
  if (needsConsole) {
    tasks.push(loadConsoleLanguagePack('zhCN'))
  }
  if (tasks.length > 0) {
    await Promise.all(tasks)
  }
}

export function readStoredInterfaceLanguage(): string {
  if (typeof window === 'undefined') return 'en'
  let storedLanguage: string | null = null
  try {
    storedLanguage = window.localStorage.getItem('i18nextLng')
  } catch {
    // A blocked Storage getter or read must not prevent the first render.
  }
  return toInterfaceLanguage(storedLanguage ?? window.navigator.language)
}

function readInitialInterfaceLanguage(): string {
  if (typeof window === 'undefined') return 'en'
  const path = window.location.pathname.replace(/\/+$/, '')
  const explicit = findHomeLangBySegment(path.slice(1))
  if (explicit) return officialHomeLangFor(explicit.interfaceLang).interfaceLang
  if (path === '') {
    try {
      const remembered = window.localStorage.getItem(HOME_LANG_STORAGE_KEY)
      if (remembered) return officialHomeLangFor(remembered).interfaceLang
    } catch {
      // The public home still has a deterministic language without storage.
    }
    if (!hasSessionHint()) return 'en'
  }
  return readStoredInterfaceLanguage()
}

i18n.use(initReactI18next).init({
  ...createI18nOptions(readInitialInterfaceLanguage()),
  debug: import.meta.env.DEV,
})

let hydratingInitialLanguage = false

// Every switch — header, login, profile, home URL — waits for that pack
// and remembers the official language only. Keep an already-remembered home
// language in sync across non-hydration switches so returning to `/` never
// reverts to a stale locale.
i18n.on('languageChanged', (language) => {
  if (typeof window === 'undefined') return
  const official = normalizeInterfaceLanguage(language)
  try {
    window.localStorage.setItem('i18nextLng', official)
    if (
      !hydratingInitialLanguage &&
      window.localStorage.getItem(HOME_LANG_STORAGE_KEY) !== null
    ) {
      window.localStorage.setItem(
        HOME_LANG_STORAGE_KEY,
        officialHomeLangFor(official).interfaceLang
      )
    }
  } catch {
    // Private mode: the choice simply is not remembered.
  }
})
installInterfaceLanguageNormalization(i18n, loadInterfaceLanguage)
export function whenInterfaceLanguageReady(): Promise<unknown> {
  hydratingInitialLanguage = true
  return i18n.changeLanguage(readInitialInterfaceLanguage()).finally(() => {
    hydratingInitialLanguage = false
  })
}

// ADTY task 9.2: <html lang> follows the interface language.
bindDocumentLang(i18n)

export default i18n

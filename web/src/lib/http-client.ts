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
import axios, {
  AxiosHeaders,
  type AxiosRequestConfig,
  type RawAxiosHeaders,
} from 'axios'
import i18next, { t } from 'i18next'

import { toIntlLocale } from '@/i18n/languages'
import {
  applyAuthRotation,
  clearAuthentication,
  getFreshAuthHeaders,
  refreshAuthentication,
} from '@/lib/auth-session'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  safeServerErrorMessage,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

declare module 'axios' {
  export interface AxiosRequestConfig {
    skipBusinessError?: boolean
    skipErrorHandler?: boolean
    disableDuplicate?: boolean
    skipAuthRefresh?: boolean
    authRetry?: boolean
    authUserId?: number
    authSessionId?: string
    acceptAuthRotation?: boolean
    singleUseAuthorization?: boolean
  }
}

export type ApiRequestConfig = AxiosRequestConfig

export const api = axios.create({
  baseURL: '',
  withCredentials: true,
  headers: {
    // no-store forbids storage; no-cache also revalidates any older cached response.
    'Cache-Control': 'no-cache, no-store',
  },
})

const inFlightGet = new Map<string, Promise<unknown>>()
const originalGet = api.get.bind(api)

function hasCustomRequestHeaders(
  headers: ApiRequestConfig['headers']
): boolean {
  if (!headers) return false
  if (headers instanceof AxiosHeaders) {
    return Object.keys(headers.toJSON()).length > 0
  }
  return Object.values(headers as Record<string, unknown>).some(
    (value) => value !== undefined
  )
}

api.get = ((url: string, config: ApiRequestConfig = {}) => {
  if (
    config.disableDuplicate ||
    config.signal ||
    config.responseType ||
    hasCustomRequestHeaders(config.headers)
  ) {
    return originalGet(url, config)
  }

  let params = '{}'
  if (config.params instanceof URLSearchParams) {
    params = config.params.toString()
  } else if (config.params) {
    params = JSON.stringify(config.params)
  }
  const sessionSID = useAuthStore.getState().auth.session?.sid || 'anonymous'
  const key = `${sessionSID}:${url}?${params}`
  const existingRequest = inFlightGet.get(key)
  if (existingRequest) return existingRequest

  const request = originalGet(url, config).finally(() => {
    inFlightGet.delete(key)
  })
  inFlightGet.set(key, request)
  return request
}) as typeof api.get

const ABSOLUTE_OR_SCHEME_URL_PATTERN = /^(?:[a-zA-Z][a-zA-Z\d+\-.]*:|\/\/)/

function isSameOriginRequest(config?: AxiosRequestConfig): boolean {
  const url = (config?.url ?? '').trim()
  const baseURL = (config?.baseURL ?? '').trim()
  const currentOrigin =
    typeof window !== 'undefined' &&
    window.location?.origin &&
    window.location.origin !== 'null'
      ? window.location.origin
      : null

  if (!currentOrigin) {
    return (
      !ABSOLUTE_OR_SCHEME_URL_PATTERN.test(url) &&
      !url.startsWith('/\\') &&
      !ABSOLUTE_OR_SCHEME_URL_PATTERN.test(baseURL) &&
      !baseURL.startsWith('/\\')
    )
  }

  try {
    if (ABSOLUTE_OR_SCHEME_URL_PATTERN.test(url)) {
      return new URL(url, currentOrigin).origin === currentOrigin
    }
    const resolvedBase = baseURL
      ? new URL(baseURL, currentOrigin)
      : new URL(currentOrigin)
    if (resolvedBase.origin !== currentOrigin) {
      return false
    }
    return new URL(url, resolvedBase).origin === currentOrigin
  } catch {
    return false
  }
}

function redirectToSignIn(): void {
  if (
    typeof window !== 'undefined' &&
    window.location.pathname !== '/sign-in'
  ) {
    window.location.replace('/sign-in')
  }
}

api.interceptors.response.use(
  (response) => {
    if (response.config.acceptAuthRotation && response.data?.success === true) {
      const payload = response.data.data
      const isReloginOrPlainBackupCodes =
        typeof payload === 'object' &&
        payload !== null &&
        ((payload as { relogin_required?: unknown }).relogin_required ===
          true ||
          (Array.isArray(
            (payload as { backup_codes?: unknown }).backup_codes
          ) &&
            typeof (payload as { access_token?: unknown }).access_token !==
              'string'))
      if (!isReloginOrPlainBackupCodes) {
        applyAuthRotation(payload)
      }
    }

    return response
  },
  async (error) => {
    const config = error?.config as ApiRequestConfig | undefined
    const skipErrorHandler = config?.skipErrorHandler
    const status = error?.response?.status

    if (status === 401 && isSameOriginRequest(config)) {
      if (config && !config.skipAuthRefresh && !config.authRetry) {
        config.authRetry = true
        const currentAuth = useAuthStore.getState().auth
        const initialUserId = config.authUserId ?? currentAuth.user?.id
        const initialSid = config.authSessionId ?? currentAuth.session?.sid
        const outcome = await refreshAuthentication()
        if (outcome.kind === 'transient_error') {
          // The original 401 says the token expired, not that access was revoked.
          throw new Error(t('Request failed'), { cause: outcome.error })
        }
        if (outcome.kind === 'authenticated') {
          const sameIdentity =
            !initialUserId ||
            (outcome.bundle.user.id === initialUserId &&
              (!initialSid || outcome.bundle.session.sid === initialSid))
          if (sameIdentity) {
            const token = outcome.bundle.access_token
            if (token) {
              const headers = AxiosHeaders.from(
                config.headers as AxiosHeaders | RawAxiosHeaders | undefined
              )
              headers.set('Authorization', `Bearer ${token}`)
              config.headers = headers
            }
            return api.request(config)
          }
          clearAuthentication(false)
          if (!skipErrorHandler) {
            handleServerError({
              message: t('Session expired!'),
              [safeServerErrorMessage]: true,
              cause: error,
            })
          }
          redirectToSignIn()
        }

        if (outcome.kind === 'anonymous' || outcome.kind === 'out_of_sync') {
          if (!skipErrorHandler) {
            handleServerError({
              message: t('Session expired!'),
              [safeServerErrorMessage]: true,
              cause: error,
            })
          }
          redirectToSignIn()
        }
      } else if (config?.authRetry) {
        clearAuthentication(false)
        if (!skipErrorHandler) {
          handleServerError({
            message: t('Session expired!'),
            [safeServerErrorMessage]: true,
            cause: error,
          })
        }
        redirectToSignIn()
      } else if (!skipErrorHandler) {
        handleServerError({
          message: t('Session expired!'),
          [safeServerErrorMessage]: true,
          cause: error,
        })
      }
    }
    if (status === 403 && isSameOriginRequest(config)) {
      const responseData = error?.response?.data as
        | { code?: unknown; error?: { code?: unknown } }
        | undefined
      const errCode = responseData?.error?.code ?? responseData?.code
      if (
        errCode === 'MUST_CHANGE_PASSWORD' ||
        errCode === 'TWOFA_REBIND_REQUIRED'
      ) {
        const currentAuth = useAuthStore.getState().auth
        if (currentAuth.user) {
          const nextMustChange =
            errCode === 'MUST_CHANGE_PASSWORD'
              ? true
              : currentAuth.user.must_change_password
          const nextRebind =
            errCode === 'TWOFA_REBIND_REQUIRED'
              ? true
              : currentAuth.user.twofa_rebind_required
          if (
            nextMustChange !== currentAuth.user.must_change_password ||
            nextRebind !== currentAuth.user.twofa_rebind_required
          ) {
            currentAuth.setUser({
              ...currentAuth.user,
              must_change_password: nextMustChange,
              twofa_rebind_required: nextRebind,
            })
          }
        }
        if (
          typeof window !== 'undefined' &&
          !window.location.pathname.startsWith('/security')
        ) {
          window.location.replace('/security')
        }
      }
    }
    if (axios.isAxiosError(error)) error.message = getServerErrorMessage(error)
    throw error
  }
)

api.interceptors.request.use(async (config) => {
  if (!isSameOriginRequest(config)) {
    return config
  }
  const acceptLanguage = toIntlLocale(
    i18next.resolvedLanguage || i18next.language
  )
  if (acceptLanguage && !config.headers.has('Accept-Language')) {
    config.headers.set('Accept-Language', acceptLanguage)
  }
  if (config.singleUseAuthorization || config.headers.has('X-Security-Proof')) {
    // Refresh before spending a proof/flow, never by replaying its request.
    config.skipAuthRefresh = true
    try {
      const headers = await getFreshAuthHeaders()
      for (const [name, value] of Object.entries(headers)) {
        config.headers.set(name, value)
      }
    } catch (error) {
      throw axios.AxiosError.from(error, undefined, config)
    }
    return config
  }
  const auth = useAuthStore.getState().auth
  if (auth.user?.id && config.authUserId === undefined) {
    config.authUserId = auth.user.id
  }
  if (auth.session?.sid && config.authSessionId === undefined) {
    config.authSessionId = auth.session.sid
  }
  const accessToken = auth.accessToken
  if (accessToken) {
    config.headers.set('Authorization', `Bearer ${accessToken}`)
  }
  return config
})

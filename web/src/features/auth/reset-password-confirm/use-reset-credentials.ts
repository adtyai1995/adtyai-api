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
import { useNavigate } from '@tanstack/react-router'
import { useEffect, useState } from 'react'

import type { ResetPasswordSearchParams } from './index'

type ResetPasswordWindow = Window & {
  __adtyReadPasswordResetLink?: () => ResetPasswordSearchParams | undefined
}

function readHashCredentials(): ResetPasswordSearchParams | null {
  if (typeof window === 'undefined' || !window.location.hash) {
    return null
  }
  const fragment = new URLSearchParams(window.location.hash.slice(1))
  const email = fragment.get('email') || undefined
  const token = fragment.get('token') || undefined
  const username = fragment.get('username') || undefined
  if (!email && !token && !username) {
    return null
  }
  return { email, token, username }
}

export function parseResetPasswordSearch(
  search: Record<string, unknown>
): ResetPasswordSearchParams {
  return {
    email: typeof search.email === 'string' ? search.email : undefined,
    token: typeof search.token === 'string' ? search.token : undefined,
    username: typeof search.username === 'string' ? search.username : undefined,
  }
}

let cachedResetCredentials: ResetPasswordSearchParams | null = null

function hasAnyCredential(
  creds: ResetPasswordSearchParams | null | undefined
): creds is ResetPasswordSearchParams {
  return Boolean(creds && (creds.email || creds.token || creds.username))
}

function consumeWindowCredentials(): ResetPasswordSearchParams | null {
  if (typeof window === 'undefined') return null
  const browser = window as ResetPasswordWindow
  const captured = browser.__adtyReadPasswordResetLink?.()
  delete browser.__adtyReadPasswordResetLink
  return hasAnyCredential(captured) ? captured : null
}

function readInitialCredentials(
  search: ResetPasswordSearchParams
): ResetPasswordSearchParams {
  const captured = consumeWindowCredentials()
  if (captured) {
    cachedResetCredentials = captured
    return captured
  }

  const hashCredentials = readHashCredentials()
  if (hashCredentials) {
    cachedResetCredentials = hashCredentials
    return hashCredentials
  }

  if (hasAnyCredential(search)) {
    const next = {
      email: search.email,
      token: search.token,
      username: search.username,
    }
    cachedResetCredentials = next
    return next
  }

  if (cachedResetCredentials) {
    return cachedResetCredentials
  }

  return {}
}

export function clearResetCredentialsCache(): void {
  cachedResetCredentials = null
}

export function usePasswordResetCredentials(
  search: ResetPasswordSearchParams,
  cleanRoute: '/reset' | '/user/reset'
): ResetPasswordSearchParams {
  const navigate = useNavigate()
  const [credentials, setCredentials] = useState<ResetPasswordSearchParams>(
    () => readInitialCredentials(search)
  )

  const { email, token, username } = search

  useEffect(() => {
    const captured = consumeWindowCredentials()
    const hashCredentials = readHashCredentials()
    const hasSearchCredentials = Boolean(email || token || username)

    if (captured) {
      cachedResetCredentials = captured
      setCredentials(captured)
    } else if (hashCredentials) {
      cachedResetCredentials = hashCredentials
      setCredentials(hashCredentials)
    } else if (hasSearchCredentials) {
      const next = { email, token, username }
      cachedResetCredentials = next
      setCredentials(next)
    }

    if (captured || hashCredentials || hasSearchCredentials) {
      void navigate({ to: cleanRoute, search: {}, hash: '', replace: true })
    }
  }, [cleanRoute, email, navigate, token, username])

  return credentials
}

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

export function usePasswordResetCredentials(
  search: ResetPasswordSearchParams,
  cleanRoute: '/reset' | '/user/reset'
): ResetPasswordSearchParams {
  const navigate = useNavigate()
  const [credentials, setCredentials] = useState<ResetPasswordSearchParams>(
    () => ({
      email: search.email,
      token: search.token,
      username: search.username,
    })
  )

  useEffect(() => {
    const browser = window as ResetPasswordWindow
    const captured = browser.__adtyReadPasswordResetLink?.()
    delete browser.__adtyReadPasswordResetLink

    const hashCredentials = readHashCredentials()
    const hasSearchCredentials =
      search.email !== undefined ||
      search.token !== undefined ||
      search.username !== undefined

    const hasCaptured = Boolean(
      captured && (captured.email || captured.token || captured.username)
    )

    if (hasCaptured && captured) {
      setCredentials(captured)
    } else if (hashCredentials) {
      setCredentials(hashCredentials)
    } else if (hasSearchCredentials) {
      setCredentials({
        email: search.email,
        token: search.token,
        username: search.username,
      })
    }

    if (hasCaptured || hashCredentials || hasSearchCredentials) {
      void navigate({ to: cleanRoute, search: {}, hash: '', replace: true })
    }
  }, [cleanRoute, navigate, search.email, search.token, search.username])

  return credentials
}

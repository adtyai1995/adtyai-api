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
import type { QueryClient, QueryFunctionContext } from '@tanstack/react-query'

import { api, getSelf, type ApiResponse } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import {
  getServerErrorSources,
  requireServerSuccess,
} from '@/lib/server-error-message'
import {
  excludesPersonalReferrals,
  useAuthStore,
  type AuthUser,
} from '@/stores/auth-store'

const referralFields = [
  'adty_has_team',
  'is_team_employee',
  'adty_team_referral_excluded',
  'adty_has_legacy_main_commissions',
  'adty_has_legacy_site_commissions',
] as const

function currentSession() {
  const { user, session } = useAuthStore.getState().auth
  return { userId: user?.id, sid: session?.sid }
}

function sameSession(initial: ReturnType<typeof currentSession>) {
  const current = currentSession()
  return current.userId === initial.userId && current.sid === initial.sid
}

function eligibilityKey(session: ReturnType<typeof currentSession>) {
  return ['personal-referral-eligibility', session.userId, session.sid ?? null]
}

// The route guard and the root focus listener share pending requests. Read
// again on each entry even when the previous response is still cached.
export async function refreshReferralEligibility(
  client: QueryClient
): Promise<AuthUser | null> {
  const initial = useAuthStore.getState().auth.user
  if (
    !initial ||
    initial.role >= ROLE.ADMIN ||
    initial.staff_site_id ||
    initial.adty_site_owner ||
    initial.adty_archived_site_owner
  ) {
    return initial
  }
  const session = currentSession()
  await client.fetchQuery({
    queryKey: eligibilityKey(session),
    staleTime: 0,
    retry: false,
    meta: { errorToast: false },
    queryFn: async ({ signal }) => {
      const response = requireServerSuccess(await getSelf(signal))
      const fresh: AuthUser = response.data
      if (!fresh || fresh.id !== initial.id) {
        throw new Error('Invalid account response')
      }
      const auth = useAuthStore.getState().auth
      if (signal.aborted || !sameSession(session) || !auth.user) return null
      // A newer authentication bundle may already have delivered a role change.
      if (
        referralFields.some((field) => initial[field] !== auth.user?.[field])
      ) {
        return null
      }
      const next = { ...auth.user }
      for (const field of referralFields) {
        next[field] = fresh[field]
      }
      if (referralFields.some((field) => next[field] !== auth.user?.[field])) {
        auth.setUser(next)
      }
      return null
    },
  })
  if (!sameSession(session)) return refreshReferralEligibility(client)
  return useAuthStore.getState().auth.user
}

export function watchReferralEligibility(
  client: QueryClient,
  onChecked?: (success: boolean) => void
) {
  let awaitingFocus = true
  const onBlur = () => {
    awaitingFocus = true
  }
  const onFocus = () => {
    if (!awaitingFocus || document.visibilityState === 'hidden') return
    awaitingFocus = false
    void refreshReferralEligibility(client).then(
      () => onChecked?.(true),
      () => onChecked?.(false)
    )
  }
  const onVisibility = () =>
    document.visibilityState === 'hidden' ? onBlur() : onFocus()
  window.addEventListener('blur', onBlur)
  window.addEventListener('focus', onFocus)
  document.addEventListener('visibilitychange', onVisibility)
  const unsubscribe = useAuthStore.subscribe(({ auth }, previous) => {
    if (
      excludesPersonalReferrals(auth.user) &&
      !excludesPersonalReferrals(previous.auth.user)
    ) {
      const scope = { authUserId: auth.user?.id }
      client.removeQueries({
        queryKey: ['referral', 'profile', scope],
        exact: true,
      })
      client.removeQueries({
        queryKey: ['adty-site-referral', 'profile', scope],
        exact: true,
      })
    }
  })
  return () => {
    unsubscribe()
    window.removeEventListener('blur', onBlur)
    window.removeEventListener('focus', onFocus)
    document.removeEventListener('visibilitychange', onVisibility)
  }
}

export async function readPersonalReferralProfile<T>(
  path: string,
  { client, signal }: QueryFunctionContext
): Promise<T> {
  const session = currentSession()
  try {
    const res = await api.get<ApiResponse<T>>(path, { signal })
    return requireServerSuccess(res.data).data
  } catch (error) {
    const teamDenied = getServerErrorSources(error).some(
      (source) =>
        source.message_key ===
        'Team accounts cannot participate in personal referral programs'
    )
    if (teamDenied && !signal.aborted && sameSession(session)) {
      // The profile may have been denied after an earlier self read began.
      await client.cancelQueries({
        queryKey: eligibilityKey(session),
        exact: true,
      })
      await refreshReferralEligibility(client).catch(() => {})
      const auth = useAuthStore.getState().auth
      if (
        sameSession(session) &&
        auth.user &&
        !excludesPersonalReferrals(auth.user)
      ) {
        auth.setUser({ ...auth.user, adty_team_referral_excluded: true })
      }
    }
    throw error
  }
}

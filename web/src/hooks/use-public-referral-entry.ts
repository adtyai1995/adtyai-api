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
import type { QueryClient } from '@tanstack/react-query'
import { createContext, useContext, useEffect, useMemo, useState } from 'react'

import {
  refreshReferralEligibility,
  watchReferralEligibility,
} from '@/features/referral/lib/eligibility'
import { resolveAuthentication } from '@/lib/auth-session'
import { ROLE } from '@/lib/roles'
import {
  type AuthUser,
  excludesPersonalReferrals,
  useAuthStore,
} from '@/stores/auth-store'

export const ReferralEntryConfirmed = createContext(false)

export function useReferralEntryConfirmation(
  client: QueryClient,
  pathname: string
) {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const sid = useAuthStore((state) => state.auth.session?.sid)
  // Returning to the same path is a new visit, even with a valid access token.
  const visit = useMemo(
    () => ({ pathname, userId, sid }),
    [pathname, userId, sid]
  )
  const [confirmed, setConfirmed] = useState<typeof visit | null>(null)
  useEffect(() => {
    let active = true
    const record = (success: boolean) => {
      if (active) setConfirmed(success ? visit : null)
    }
    const stop = watchReferralEligibility(client, record)
    if (
      visit.userId &&
      !excludesPersonalReferrals(useAuthStore.getState().auth.user)
    ) {
      void refreshReferralEligibility(client).then(
        () => record(true),
        () => record(false)
      )
    }
    return () => {
      active = false
      stop()
    }
  }, [client, visit])
  return confirmed === visit
}

export function usePublicReferralEntry(enabled: boolean): boolean {
  const entryConfirmed = useContext(ReferralEntryConfirmed)
  const user = useAuthStore((state) => state.auth.user)
  const confirmed = useAuthStore(
    (state) => state.auth.bootstrapState === 'complete'
  )
  const needsSession = enabled && !user && !confirmed
  useEffect(() => {
    if (!needsSession) return
    // A missing hint can coexist with a valid refresh cookie. The resolver
    // shares the in-flight request between public entries and route guards.
    const resolve = () => {
      void resolveAuthentication()
    }
    resolve()
    window.addEventListener('focus', resolve)
    return () => window.removeEventListener('focus', resolve)
  }, [needsSession])
  return (
    enabled &&
    !needsSession &&
    (!user || entryConfirmed) &&
    !excludesPersonalReferrals(user) &&
    !hasNoPersonalReferralPage(user)
  )
}

// Administrators, active site owners and archived site owners have no personal
// referral page: the server refuses it for them, and the top bar and sidebar
// already hide the entry. Every public entry has to follow the same rule.
function hasNoPersonalReferralPage(user?: AuthUser | null) {
  return Boolean(
    user &&
    (user.role >= ROLE.ADMIN ||
      user.adty_site_owner === true ||
      user.adty_archived_site_owner === true)
  )
}

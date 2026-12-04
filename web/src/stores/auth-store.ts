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
import { create } from 'zustand'

import type { AdminCapabilities } from '@/lib/admin-permissions'
import type { LoginChallenge } from '@/lib/secure-verification-types'

export type UserPermissions = {
  sidebar_settings?: boolean
  sidebar_modules?: Record<string, unknown>
  admin_permissions?: AdminCapabilities
}

export interface AuthUser {
  has_password?: boolean
  id: number
  username: string
  display_name?: string
  email?: string
  role: number
  status?: number
  group?: string
  quota?: number
  used_quota?: number
  request_count?: number
  telegram_id?: string
  language?: string
  setting?: Record<string, unknown> | string
  sidebar_modules?: string
  permissions?: UserPermissions
  /** adty: the user owns an active, paused or closing reseller site (task 11.6). */
  adty_archived_site_owner?: boolean
  adty_site_owner?: boolean
  /** True when the referral program is enabled for the current site. */
  adty_referral_enabled?: boolean
  /** True when a main-site user migrated from a closed sub-site still has legacy sub-site commissions. */
  adty_has_legacy_site_commissions?: boolean
  adty_has_legacy_main_commissions?: boolean
  adty_team_referral_excluded?: boolean
  /** True when the user belongs to an active team or led a closed team. */
  adty_has_team?: boolean
  /** True when the user is an independent team employee without a personal wallet or referral account. */
  is_team_employee?: boolean
  /** Reseller sub-site id for sub-site customers; 0 for main-site accounts. */
  site_id?: number
  /** Dedicated employee identity; never grants owner or administrator authority. */
  staff_site_id?: number
  /** Set when an owner must accept the current site agreement before the owner center opens. */
  site_terms_required?: boolean
  site_terms_version?: string
  /** Forced password rotation (e.g. break-glass recovery); locks navigation to /security until cleared. */
  must_change_password?: boolean
  /** Forced 2FA rebind after break-glass 2FA reset; locks navigation to /security until cleared. */
  twofa_rebind_required?: boolean
}

export function excludesPersonalReferrals(user?: AuthUser | null) {
  return (
    user?.adty_team_referral_excluded === true ||
    user?.adty_has_team === true ||
    user?.is_team_employee === true
  )
}

export function hasTeamCommissionHistory(user?: AuthUser | null) {
  return (
    excludesPersonalReferrals(user) &&
    (user?.adty_has_legacy_main_commissions === true ||
      user?.adty_has_legacy_site_commissions === true)
  )
}

export interface LoginSession {
  sid: string
  current: boolean
  login_method: string
  ip: string
  user_agent: string
  created_at: number
  last_active_at: number
  expires_at: number
}

export interface AuthBundle {
  access_token: string
  token_type: 'Bearer' | string
  access_expires_at: number
  user: AuthUser
  session: LoginSession
}

export type AuthBootstrapState = 'idle' | 'checking' | 'complete'

interface PendingLoginVerification {
  challenge: LoginChallenge
  redirectTo?: string
}

interface AuthState {
  auth: {
    user: AuthUser | null
    accessToken: string | null
    accessExpiresAt: number | null
    session: LoginSession | null
    pendingLoginVerification: PendingLoginVerification | null
    bootstrapState: AuthBootstrapState
    setBundle: (bundle: AuthBundle) => void
    setUser: (user: AuthUser | null) => void
    setPendingLoginVerification: (
      pending: PendingLoginVerification | null
    ) => void
    setBootstrapState: (bootstrapState: AuthBootstrapState) => void
    reset: (bootstrapState?: AuthBootstrapState) => void
  }
}

export const useAuthStore = create<AuthState>()((set) => ({
  auth: {
    user: null,
    accessToken: null,
    accessExpiresAt: null,
    session: null,
    pendingLoginVerification: null,
    bootstrapState: 'idle',
    setBundle: (bundle) =>
      set((state) => ({
        ...state,
        auth: {
          ...state.auth,
          user: bundle.user,
          accessToken: bundle.access_token,
          accessExpiresAt: bundle.access_expires_at,
          session: bundle.session,
          pendingLoginVerification: null,
          bootstrapState: 'complete',
        },
      })),
    setUser: (user) =>
      set((state) => ({
        ...state,
        auth: {
          ...state.auth,
          user,
          pendingLoginVerification:
            state.auth.user?.id === user?.id
              ? state.auth.pendingLoginVerification
              : null,
        },
      })),
    setPendingLoginVerification: (pendingLoginVerification) =>
      set((state) => ({
        ...state,
        auth: { ...state.auth, pendingLoginVerification },
      })),
    setBootstrapState: (bootstrapState) =>
      set((state) => ({
        ...state,
        auth: { ...state.auth, bootstrapState },
      })),
    reset: (bootstrapState = 'complete') =>
      set((state) => ({
        ...state,
        auth: {
          ...state.auth,
          user: null,
          accessToken: null,
          accessExpiresAt: null,
          session: null,
          pendingLoginVerification: null,
          bootstrapState,
        },
      })),
  },
}))

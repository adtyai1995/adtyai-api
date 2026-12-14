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
import axios from 'axios'

import { api, type ApiRequestConfig } from '@/lib/http-client'
import { authRequestOptions, authResult } from '@/lib/secure-verification'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

export {
  applyAuthBundle,
  clearAuthenticatedClientState,
  getFreshAuthHeaders,
  isAuthBundle,
} from '@/lib/auth-session'
export { api }
export type { ApiRequestConfig }

/** Shared server envelope returned by JSON API endpoints. */
export type ApiResponse<T = unknown> = {
  success: boolean
  message?: string
  message_key?: string
  code?: string
  data: T
}

/** Request config carrying a single-use step-up security proof header. */
export function securityProofConfig(
  proof: string,
  extra?: ApiRequestConfig
): ApiRequestConfig {
  return {
    ...extra,
    headers: {
      ...extra?.headers,
      'X-Security-Proof': proof,
    },
    singleUseAuthorization: true,
  }
}

interface LogoutRuntime {
  getExpectedSID: () => string | undefined
  getAccessToken: () => string | null
  request: (
    expectedSID?: string
  ) => Promise<{ success: boolean; message: string }>
  revokeStaleSession?: (sid: string, accessToken: string) => Promise<void>
}

async function executeLogout(
  runtime: LogoutRuntime
): Promise<{ success: boolean; message: string }> {
  const sid = runtime.getExpectedSID()
  try {
    return await runtime.request(sid)
  } catch (error: unknown) {
    const code = axios.isAxiosError(error)
      ? error.response?.data?.code
      : undefined
    if (
      axios.isAxiosError(error) &&
      error.response?.status === 409 &&
      code === 'AUTH_SESSION_MISMATCH'
    ) {
      // R9-P1-10: The browser refresh cookie already belongs to another session.
      // Never refresh into and sign out that account; best-effort revoke only
      // this tab's stale sid without cookies and let this tab clear local state.
      const token = runtime.getAccessToken()
      if (sid && token && runtime.revokeStaleSession) {
        try {
          await runtime.revokeStaleSession(sid, token)
        } catch {
          // Best-effort stale-session revocation only.
        }
      }
      return { success: true, message: '' }
    }
    throw error
  }
}

/** Signs out the current user session without affecting another tab's session on mismatch. */
export async function logout(): Promise<{ success: boolean; message: string }> {
  return executeLogout({
    getExpectedSID: () => useAuthStore.getState().auth.session?.sid,
    getAccessToken: () => useAuthStore.getState().auth.accessToken,
    request: async (sid) => {
      const res = await api.post('/api/user/auth/logout', undefined, {
        headers: sid ? { 'X-Auth-Session': sid } : undefined,
        skipAuthRefresh: true,
        skipErrorHandler: true,
      })
      return res.data
    },
    revokeStaleSession: async (sid, accessToken) => {
      if (typeof globalThis.fetch !== 'function') return
      await globalThis.fetch('/api/user/auth/logout', {
        method: 'POST',
        credentials: 'omit',
        headers: {
          Authorization: `Bearer ${accessToken}`,
          'X-Auth-Session': sid,
        },
      })
    },
  })
}

// ============================================================================
// User APIs
// ============================================================================

export async function getSelf(signal?: AbortSignal) {
  const res = await api.get('/api/user/self', {
    skipErrorHandler: true,
    signal,
  })
  return res.data
}

export async function getUserModels(): Promise<{
  success: boolean
  message?: string
  data?: string[]
}> {
  const res = await api.get('/api/user/models')
  return res.data
}

export type UserGroupQuotes = {
  price_scope?: 'personal' | 'team'
  team_group_ratio?: Record<string, number>
  team_price_unavailable?: boolean
  success: boolean
  message?: string
  data?: Record<string, { desc: string; ratio: number | string }>
}

export async function getUserGroups(
  signal?: AbortSignal
): Promise<UserGroupQuotes> {
  const res = await api.get('/api/user/self/groups', { signal })
  return res.data
}

// ============================================================================
// System APIs
// ============================================================================

export interface NotificationInbox {
  notice: string
  notice_key: string
  announcements: Record<string, unknown>[]
  read_keys: string[]
  next_ticket_before_id?: number
  next_before_id?: number
  unread_publications?: number
}

export async function getNotificationInbox(
  beforeId = 0,
  ticketBefore = 0
): Promise<NotificationInbox> {
  const response = await api.get('/api/adty/notifications', {
    params: { before_id: beforeId, ticket_before: ticketBefore },
  })
  return requireServerSuccess(response.data).data as NotificationInbox
}

export async function getAnnouncementDetail(
  key: string
): Promise<Record<string, unknown>> {
  const response = await api.get(
    `/api/adty/notifications/announcements/${encodeURIComponent(key)}`
  )
  return requireServerSuccess(response.data).data as Record<string, unknown>
}

/** Removes one announcement from this account's inbox; it does not affect other readers. */
export async function hideNotification(key: string): Promise<void> {
  const res = await api.post('/api/adty/notifications/hide', { key })
  requireServerSuccess(res.data)
}

export async function readNotifications(keys: string[]): Promise<void> {
  const response = await api.post('/api/adty/notifications/read', { keys })
  requireServerSuccess(response.data)
}

export async function getStatus() {
  const res = await api.get('/api/status')
  return requireServerSuccess(res.data)?.data as Record<string, unknown>
}

export async function getNotice(): Promise<{
  success: boolean
  message?: string
  data?: string
}> {
  // Drop the client's global `Cache-Control: no-store` for this public,
  // non-user-specific payload. `no-store` forbids the browser from keeping a
  // copy at all, so it would never hold an ETag to revalidate with and the
  // server could never answer 304. The server sends `no-cache`, so the browser
  // still revalidates on every request and an admin edit shows up immediately.
  const res = await api.get('/api/notice', {
    headers: { 'Cache-Control': null },
  })
  return res.data
}

// ============================================================================
// 2FA Management APIs
// ============================================================================

export function disable2FA(
  proofToken: string,
  signal?: AbortSignal
): Promise<{
  committed?: boolean
  relogin_required?: boolean
  notification_warning?: boolean
}> {
  return authResult(
    api.post(
      '/api/user/2fa/disable',
      {},
      {
        ...authRequestOptions,
        headers: { 'X-Security-Proof': proofToken },
        acceptAuthRotation: true,
        singleUseAuthorization: true,
        signal,
      }
    )
  )
}

export function regenerate2FABackupCodes(
  proofToken: string,
  signal?: AbortSignal
): Promise<{
  backup_codes: string[]
  relogin_required?: boolean
  notification_warning?: boolean
}> {
  return authResult(
    api.post(
      '/api/user/2fa/backup_codes',
      {},
      {
        ...authRequestOptions,
        headers: { 'X-Security-Proof': proofToken },
        acceptAuthRotation: true,
        singleUseAuthorization: true,
        signal,
      }
    )
  )
}

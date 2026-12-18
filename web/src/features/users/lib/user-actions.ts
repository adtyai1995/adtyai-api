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
import { USER_ROLE } from '../constants'
import type { ManageUserAction } from '../types'

// ============================================================================
// User Action Messages & Permission Guards
// ============================================================================

const ACTION_MESSAGES: Record<ManageUserAction, string> = {
  enable: 'User enabled successfully',
  disable: 'User disabled successfully',
  promote: 'User promoted to admin successfully',
  demote: 'User demoted to regular user successfully',
  delete: 'User deleted successfully',
  add_quota: 'Quota adjusted successfully',
}

/**
 * Get success message for user management action
 */
export function getUserActionMessage(action: ManageUserAction): string {
  return ACTION_MESSAGES[action]
}

export function isAnySiteOwner(
  user:
    | {
        adty_site_owner?: boolean
        adty_archived_site_owner?: boolean
        is_site_owner?: boolean
      }
    | null
    | undefined
): boolean {
  if (!user) return false
  return Boolean(
    user.adty_site_owner || user.adty_archived_site_owner || user.is_site_owner
  )
}

/**
 * Determine whether `operator` is allowed to perform sensitive management
 * actions (disable, enable, reset 2FA, reset password, clear bindings, delete)
 * against `target`. Root accounts and self-targeted mutations are blocked, and
 * non-root admins may only manage users with a strictly lower role.
 */
export function canManageTargetUser(
  operator: { id: number; role: number } | null | undefined,
  target: { id: number; role: number }
): boolean {
  if (!operator) return false
  if (target.role >= USER_ROLE.ROOT) return false
  if (operator.id === target.id) return false
  if (operator.role >= USER_ROLE.ROOT) return true
  return operator.role > target.role
}

/**
 * Determine whether `operator` may perform high-risk security credential
 * actions (password reset/change, 2FA reset, or clearing email/Telegram
 * bindings) against `target`. Matches backend `adtyGuardSiteOwnerSecurityChange`:
 * only Root may modify any active or archived site owner's security credentials.
 */
export function canManageTargetSecurity(
  operator: { id: number; role: number } | null | undefined,
  target: {
    id: number
    role: number
    adty_site_owner?: boolean
    adty_archived_site_owner?: boolean
    is_site_owner?: boolean
  }
): boolean {
  if (!canManageTargetUser(operator, target)) return false
  if (isAnySiteOwner(target) && (operator?.role ?? 0) < USER_ROLE.ROOT) {
    return false
  }
  return true
}

/**
 * Determine whether `operator` may reset or manually change `target`'s
 * password. Matches backend `adtyGuardSiteOwnerPasswordChange`: only Root may
 * change any active or archived site owner's password.
 */
export function canResetTargetPassword(
  operator: { id: number; role: number } | null | undefined,
  target: {
    id: number
    role: number
    adty_site_owner?: boolean
    adty_archived_site_owner?: boolean
    is_site_owner?: boolean
  }
): boolean {
  return canManageTargetSecurity(operator, target)
}

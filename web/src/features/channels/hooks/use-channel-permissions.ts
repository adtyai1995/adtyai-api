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
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

interface ChannelPermissions {
  canCreate: boolean
  canWrite: boolean
  canSensitiveWrite: boolean
  canOperate: boolean
  canDelete: boolean
  canBindTaskPlugin: boolean
}

export function getChannelPermissions(
  user: AuthUser | null | undefined
): ChannelPermissions {
  return {
    canCreate: hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.CREATE
    ),
    canWrite: hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.WRITE
    ),
    canSensitiveWrite: hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
    ),
    canOperate: hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.OPERATE
    ),
    canDelete: hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.DELETE
    ),
    canBindTaskPlugin: hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.TASK_PLUGIN,
      ADMIN_PERMISSION_ACTIONS.BIND
    ),
  }
}

export function useChannelPermissions(): ChannelPermissions {
  const currentUser = useAuthStore((s) => s.auth.user)
  return getChannelPermissions(currentUser)
}

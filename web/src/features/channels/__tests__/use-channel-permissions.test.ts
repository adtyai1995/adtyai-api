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
import { describe, expect, it } from 'vitest'

import { ROLE } from '@/lib/roles'
import type { AuthUser } from '@/stores/auth-store'

import { getChannelPermissions } from '../hooks/use-channel-permissions'

describe('getChannelPermissions', () => {
  it('returns all false for unauthenticated users', () => {
    expect(getChannelPermissions(null)).toEqual({
      canCreate: false,
      canWrite: false,
      canSensitiveWrite: false,
      canOperate: false,
      canDelete: false,
      canBindTaskPlugin: false,
    })
  })

  it('grants every channel capability to super admins', () => {
    const root = { id: 1, role: ROLE.SUPER_ADMIN } as AuthUser
    expect(getChannelPermissions(root)).toEqual({
      canCreate: true,
      canWrite: true,
      canSensitiveWrite: true,
      canOperate: true,
      canDelete: true,
      canBindTaskPlugin: true,
    })
  })

  it('reflects granular admin permission flags accurately', () => {
    const operator = {
      id: 2,
      role: ROLE.ADMIN,
      permissions: {
        admin_permissions: {
          channel: {
            operate: true,
            write: true,
            create: false,
            delete: false,
            sensitive_write: false,
          },
          task_plugin: {
            bind: true,
          },
        },
      },
    } as unknown as AuthUser

    expect(getChannelPermissions(operator)).toEqual({
      canCreate: false,
      canWrite: true,
      canSensitiveWrite: false,
      canOperate: true,
      canDelete: false,
      canBindTaskPlugin: true,
    })
  })
})

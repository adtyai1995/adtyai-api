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

import { USER_ROLE } from '../constants'
import {
  canManageTargetSecurity,
  canResetTargetPassword,
} from '../lib/user-actions'

describe('canManageTargetSecurity (R18-01)', () => {
  const root = { id: 1, role: USER_ROLE.ROOT }
  const admin = { id: 2, role: USER_ROLE.ADMIN }

  it('blocks non-root admin from modifying active or archived site owner security credentials', () => {
    const activeOwner = {
      id: 10,
      role: USER_ROLE.USER,
      adty_site_owner: true,
    }
    const archivedOwner = {
      id: 11,
      role: USER_ROLE.USER,
      adty_archived_site_owner: true,
    }

    expect(canManageTargetSecurity(admin, activeOwner)).toBe(false)
    expect(canManageTargetSecurity(admin, archivedOwner)).toBe(false)
    expect(canResetTargetPassword(admin, activeOwner)).toBe(false)
    expect(canResetTargetPassword(admin, archivedOwner)).toBe(false)

    expect(canManageTargetSecurity(root, activeOwner)).toBe(true)
    expect(canManageTargetSecurity(root, archivedOwner)).toBe(true)
  })

  it('allows non-root admin on regular non-owner users and blocks self/root targets', () => {
    const regularUser = { id: 20, role: USER_ROLE.USER }

    expect(canManageTargetSecurity(admin, regularUser)).toBe(true)
    expect(canManageTargetSecurity(admin, admin)).toBe(false)
    expect(canManageTargetSecurity(admin, root)).toBe(false)
    expect(canManageTargetSecurity(root, root)).toBe(false)
  })
})

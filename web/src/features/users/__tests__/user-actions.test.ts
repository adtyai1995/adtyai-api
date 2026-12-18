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
